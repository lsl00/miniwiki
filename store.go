package main

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const (
	mdExt       = ".md"
	filesDir    = "_files"
	maxPageSize = 4 << 20  // 单个页面最大 4 MiB
	maxUpload   = 16 << 20 // 单个附件最大 16 MiB
)

var (
	ErrInvalidPath = errors.New("非法的路径")
	ErrNotFound    = errors.New("资源不存在")
	ErrTooLarge    = errors.New("内容超出大小限制")
	ErrUnsupported = errors.New("不支持的文件类型")
	ErrBadFile     = errors.New("文件内容无效")
	ErrExists      = errors.New("目标已存在")
)

// allowedFiles 是唯一允许上传/下载的附件类型白名单。
// 刻意排除 svg / html / js：它们可以在浏览器中执行脚本。
var allowedFiles = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".pdf":  "application/pdf",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/plain; charset=utf-8",
	".csv":  "text/plain; charset=utf-8",
	".json": "text/plain; charset=utf-8",
	".zip":  "application/zip",
}

// Page 是一个 Markdown 页面在内存中的索引。
type Page struct {
	ID        string
	Title     string
	Text      []byte
	Mod       time.Time
	Size      int64
	DocLinks  []string // 已解析成根相对页面 ID 的普通 Markdown 链接
	WikiLinks []string // [[...]] 中的原始目标，稍后结合全部页面解析
}

// TreeNode 是侧边栏目录树节点。
type TreeNode struct {
	Name     string
	ID       string
	Title    string
	IsDir    bool
	Active   bool
	Open     bool
	Children []*TreeNode
}

// Snapshot 是某一时刻整个 Wiki 的只读视图，可安全并发使用。
type Snapshot struct {
	Pages map[string]*Page
	Links map[string][]string // 目标页面 ID -> 来源页面 ID（去重、排序）
}

// Store 以本地目录为唯一数据源，保存 Markdown 文件与附件。
type Store struct {
	Root string

	mu    sync.Mutex
	pages map[string]*Page // 上次快照，用于按 mtime/size 复用解析结果
}

func NewStore(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	return &Store{Root: real}, nil
}

// ---------- 路径安全 ----------

// cleanID 把用户输入规范化为 "a/b/c" 形式的页面 ID（不含 .md）。
// 任何可能越界或隐藏的片段都会被拒绝。
func cleanID(id string) (string, error) {
	id = strings.ReplaceAll(id, "\\", "/")
	id = strings.TrimSpace(id)
	if id == "" {
		return "", ErrInvalidPath
	}
	if strings.HasSuffix(strings.ToLower(id), mdExt) {
		id = id[:len(id)-len(mdExt)]
	}
	if strings.HasPrefix(id, "/") {
		return "", ErrInvalidPath
	}
	segs := strings.Split(id, "/")
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return "", ErrInvalidPath
		}
		if !validSegment(s) {
			return "", ErrInvalidPath
		}
		out = append(out, s)
	}
	return strings.Join(out, "/"), nil
}

func validSegment(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "_") {
		return false
	}
	if utf8.RuneCountInString(s) > 120 || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '#', '%':
			return false
		}
	}
	return true
}

// within 判断 p 是否严格位于 root 之内（root 本身不算）。
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func (s *Store) pagePath(id string) (string, error) {
	cid, err := cleanID(id)
	if err != nil {
		return "", err
	}
	full := filepath.Join(s.Root, filepath.FromSlash(cid)+mdExt)
	if !within(s.Root, full) {
		return "", ErrInvalidPath
	}
	return full, nil
}

// resolveExisting 解析符号链接并确认最终路径仍在数据目录内。
func (s *Store) resolveExisting(p string) (string, error) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	if !within(s.Root, real) {
		return "", ErrInvalidPath
	}
	return real, nil
}

// ensureDir 创建目录，同时拒绝经由符号链接逃逸到数据目录之外。
func (s *Store) ensureDir(dir string) error {
	if dir != s.Root && !within(s.Root, dir) {
		return ErrInvalidPath
	}
	for cur := dir; ; cur = filepath.Dir(cur) {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if real != s.Root && !within(s.Root, real) {
				return ErrInvalidPath
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ErrInvalidPath
		}
	}
	return os.MkdirAll(dir, 0o755)
}

func atomicWrite(name string, data []byte) error {
	dir := filepath.Dir(name)
	f, err := os.CreateTemp(dir, ".mw-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, name); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// ---------- 页面读写 ----------

func (s *Store) Read(id string) ([]byte, string, error) {
	full, err := s.pagePath(id)
	if err != nil {
		return nil, "", err
	}
	real, err := s.resolveExisting(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, "", err
	}
	if info.IsDir() || info.Size() > maxPageSize {
		return nil, "", ErrNotFound
	}
	b, err := os.ReadFile(real)
	if err != nil {
		return nil, "", err
	}
	cid, _ := cleanID(id)
	return b, cid, nil
}

func (s *Store) Write(id string, data []byte) (string, error) {
	cid, err := cleanID(id)
	if err != nil {
		return "", err
	}
	if len(data) > maxPageSize {
		return "", ErrTooLarge
	}
	full, err := s.pagePath(cid)
	if err != nil {
		return "", err
	}
	if err := s.ensureDir(filepath.Dir(full)); err != nil {
		return "", err
	}
	// 已存在的文件如果是指向数据目录之外的符号链接，拒绝写入。
	if info, err := os.Lstat(full); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		real, err := s.resolveExisting(full)
		if err != nil {
			return "", err
		}
		full = real
	}
	if err := atomicWrite(full, data); err != nil {
		return "", err
	}
	return cid, nil
}

func (s *Store) Delete(id string) error {
	full, err := s.pagePath(id)
	if err != nil {
		return err
	}
	real, err := s.resolveExisting(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if err := os.Remove(real); err != nil {
		return err
	}
	// 顺手清理变空的目录。
	for dir := filepath.Dir(real); dir != s.Root && within(s.Root, dir); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			break
		}
	}
	return nil
}

// Rename 移动页面文件（可同时更换目录）。链接更新由调用方负责。
func (s *Store) Rename(oldID, newID string) (string, error) {
	oldCID, err := cleanID(oldID)
	if err != nil {
		return "", err
	}
	newCID, err := cleanID(newID)
	if err != nil {
		return "", err
	}
	if oldCID == newCID {
		return oldCID, nil
	}
	oldFull, err := s.pagePath(oldCID)
	if err != nil {
		return "", err
	}
	newFull, err := s.pagePath(newCID)
	if err != nil {
		return "", err
	}
	oldReal, err := s.resolveExisting(oldFull)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", err
	}
	if info, err := os.Stat(oldReal); err != nil || !info.Mode().IsRegular() {
		return "", ErrNotFound
	}
	if _, err := os.Lstat(newFull); err == nil {
		return "", ErrExists
	}
	if err := s.ensureDir(filepath.Dir(newFull)); err != nil {
		return "", err
	}
	if err := os.Rename(oldReal, newFull); err != nil {
		return "", err
	}
	for dir := filepath.Dir(oldReal); dir != s.Root && within(s.Root, dir); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break
		}
	}
	return newCID, nil
}

// ---------- 快照 / 索引 ----------

func (s *Store) Snapshot() (*Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := make(map[string]*Page, len(s.pages))
	err := filepath.WalkDir(s.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == s.Root {
				return err
			}
			return nil // 跳过无权限项，不让单个文件拖垮整站
		}
		name := d.Name()
		if d.IsDir() {
			if p != s.Root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(name), mdExt) {
			return nil
		}
		rel, err := filepath.Rel(s.Root, p)
		if err != nil {
			return nil
		}
		id := strings.TrimSuffix(filepath.ToSlash(rel), filepath.Ext(name))
		if !validIDPath(id) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if old, ok := s.pages[id]; ok && old.Size == info.Size() && old.Mod.Equal(info.ModTime()) {
			next[id] = old
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || len(b) > maxPageSize {
			return nil
		}
		next[id] = &Page{
			ID:        id,
			Title:     extractTitle(id, b),
			Text:      b,
			Mod:       info.ModTime(),
			Size:      info.Size(),
			DocLinks:  extractDocLinks(id, b),
			WikiLinks: extractWikiLinks(b),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.pages = next
	return newSnapshot(next), nil
}

func validIDPath(id string) bool {
	_, err := cleanID(id)
	return err == nil
}

func newSnapshot(pages map[string]*Page) *Snapshot {
	lr := newLinkResolver(pages, "")
	links := make(map[string][]string, len(pages))
	for _, p := range pages {
		seen := map[string]bool{}
		add := func(target string) {
			if target == p.ID || seen[target] {
				return
			}
			if _, ok := pages[target]; !ok {
				return
			}
			seen[target] = true
			links[target] = append(links[target], p.ID)
		}
		for _, t := range p.DocLinks {
			if real, ok := lr.lookup(t); ok {
				add(real)
			}
		}
		for _, w := range p.WikiLinks {
			if t, ok := lr.wikiTarget(p.ID, w); ok {
				add(t)
			}
		}
	}
	for k := range links {
		sort.Strings(links[k])
	}
	return &Snapshot{Pages: pages, Links: links}
}

func (sn *Snapshot) Backlinks(id string) []*Page {
	var out []*Page
	for _, src := range sn.Links[id] {
		if p, ok := sn.Pages[src]; ok {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	return out
}

func (sn *Snapshot) FirstPageID() string {
	ids := make([]string, 0, len(sn.Pages))
	for id := range sn.Pages {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// HomePageID 依次尝试 index / home / readme，找不到则退化为字典序第一页。
func (sn *Snapshot) HomePageID() string {
	lr := newLinkResolver(sn.Pages, "")
	for _, c := range []string{"index", "home", "readme"} {
		if id, ok := lr.lookup(c); ok {
			return id
		}
	}
	return sn.FirstPageID()
}

func (sn *Snapshot) Tree(current string) []*TreeNode {
	type dir struct {
		name  string
		id    string
		dirs  map[string]*dir
		pages []*TreeNode
	}
	root := &dir{dirs: map[string]*dir{}}
	for _, p := range sn.Pages {
		segs := strings.Split(p.ID, "/")
		cur := root
		for _, s := range segs[:len(segs)-1] {
			next := cur.dirs[s]
			if next == nil {
				next = &dir{name: s, id: path.Join(cur.id, s), dirs: map[string]*dir{}}
				cur.dirs[s] = next
			}
			cur = next
		}
		cur.pages = append(cur.pages, &TreeNode{Name: segs[len(segs)-1], ID: p.ID, Title: p.Title})
	}
	var build func(d *dir) ([]*TreeNode, bool)
	build = func(d *dir) ([]*TreeNode, bool) {
		names := make([]string, 0, len(d.dirs))
		for n := range d.dirs {
			names = append(names, n)
		}
		sort.Strings(names)
		out := make([]*TreeNode, 0, len(names)+len(d.pages))
		open := false
		for _, n := range names {
			kids, active := build(d.dirs[n])
			out = append(out, &TreeNode{Name: n, ID: d.dirs[n].id, Title: n, IsDir: true, Children: kids, Open: active})
			open = open || active
		}
		sort.Slice(d.pages, func(i, j int) bool { return d.pages[i].ID < d.pages[j].ID })
		for _, p := range d.pages {
			if p.ID == current {
				p.Active = true
				open = true
			}
			out = append(out, p)
		}
		return out, open
	}
	tree, _ := build(root)
	return tree
}

// ---------- 标题与链接 ----------

var (
	h1Re       = regexp.MustCompile(`^#[ \t]+(.*?)[ \t]*$`)
	badTitleRe = regexp.MustCompile(`[\\/:*?"<>|#%\[\]\x00-\x1f\x7f]+`)
)

func extractTitle(id string, src []byte) string {
	inFence := false
	for _, line := range strings.Split(string(src), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := h1Re.FindStringSubmatch(t); m != nil {
			title := strings.TrimSpace(strings.TrimRight(m[1], "#"))
			if title != "" {
				return title
			}
		}
	}
	if b := path.Base(id); b != "." && b != "/" && b != "" {
		return strings.ReplaceAll(b, "-", " ")
	}
	return id
}

// firstH1 返回文档最外层第一个一级标题的纯文本；没有则返回空串。
// 代码块、引用块里的 # 不算“最顶层标题”。
func firstH1(src []byte) string {
	if len(src) == 0 {
		return ""
	}
	doc := refParser.Parse(text.NewReader(src))
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.Heading)
		if !ok || h.Level != 1 {
			continue
		}
		return strings.TrimSpace(nodeText(h, src))
	}
	return ""
}

// nodeText 拼接节点下所有可见文本，忽略强调、链接等行内标记。
func nodeText(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := c.(type) {
		case *ast.Text:
			b.Write(v.Value(src))
		case *ast.String:
			b.Write(v.Value)
		case *ast.AutoLink:
			b.Write(v.Label(src))
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// slugTitle 把一级标题转成可直接用作文件名的片段（不含目录）。
// 非法字符替换为 -，保留中英文与空格；结果不合法时返回空串。
func slugTitle(title string) string {
	s := strings.Join(strings.Fields(title), " ")
	s = badTitleRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, " .-_")
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	if r := []rune(s); len(r) > 120 {
		s = strings.Trim(string(r[:120]), " .-_")
	}
	if s == "" || !validSegment(s) {
		return ""
	}
	return s
}

func extractDocLinks(from string, src []byte) []string {
	var out []string
	doc := refParser.Parse(text.NewReader(src))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if l, ok := n.(*ast.Link); ok {
				if _, isWiki := wikiRef(l); isWiki {
					return ast.WalkContinue, nil
				}
				if id, _, ok := docRef(from, string(l.Destination)); ok {
					out = append(out, id)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	return out
}

func extractWikiLinks(src []byte) []string {
	var out []string
	doc := refParser.Parse(text.NewReader(src))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if l, ok := n.(*ast.Link); ok {
				if ref, isWiki := wikiRef(l); isWiki {
					out = append(out, ref)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	return out
}

// ---------- 搜索 ----------

type Part struct {
	Text  string
	Match bool
}

type Hit struct {
	ID      string
	Title   string
	Parts   []Part
	InTitle bool
	Score   int
}

func (sn *Snapshot) Search(q string) []Hit {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil
	}
	if utf8.RuneCountInString(q) > 100 {
		q = string([]rune(q)[:100])
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(q))
	if err != nil {
		return nil
	}
	var hits []Hit
	for _, p := range sn.Pages {
		body := string(p.Text)
		inTitle := re.MatchString(p.Title)
		locs := re.FindAllStringIndex(body, -1)
		if !inTitle && len(locs) == 0 {
			continue
		}
		h := Hit{ID: p.ID, Title: p.Title, InTitle: inTitle}
		switch {
		case len(locs) > 0:
			h.Parts = snippetParts(body, locs[0], re)
			h.Score = 10 + min(len(locs), 20)*5
		default:
			h.Parts = []Part{{Text: clip(body, 160)}}
		}
		if inTitle {
			h.Score += 100
		}
		hits = append(hits, h)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return strings.ToLower(hits[i].Title) < strings.ToLower(hits[j].Title)
	})
	if len(hits) > 100 {
		hits = hits[:100]
	}
	return hits
}

func snippetParts(body string, loc []int, re *regexp.Regexp) []Part {
	start := loc[0] - 60
	if start < 0 {
		start = 0
	}
	for start > 0 && !utf8.RuneStart(body[start]) {
		start--
	}
	end := loc[1] + 140
	if end > len(body) {
		end = len(body)
	}
	for end < len(body) && !utf8.RuneStart(body[end]) {
		end++
	}
	text := strings.Join(strings.Fields(body[start:end]), " ")
	var parts []Part
	last := 0
	for _, m := range re.FindAllStringIndex(text, -1) {
		if m[0] > last {
			parts = append(parts, Part{Text: text[last:m[0]]})
		}
		parts = append(parts, Part{Text: text[m[0]:m[1]], Match: true})
		last = m[1]
	}
	if last < len(text) {
		parts = append(parts, Part{Text: text[last:]})
	}
	if start > 0 && len(parts) > 0 {
		parts[0].Text = "…" + parts[0].Text
	}
	if end < len(body) && len(parts) > 0 {
		parts[len(parts)-1].Text += "…"
	}
	return parts
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ---------- 附件 ----------

// SaveFile 保存附件，返回存储后的文件名。附件扁平存放在 _files/ 下。
func (s *Store) SaveFile(name string, r io.Reader) (string, error) {
	base := sanitizeUploadName(name)
	ext := strings.ToLower(filepath.Ext(base))
	ctype, ok := allowedFiles[ext]
	if !ok || base == "" {
		return "", ErrUnsupported
	}
	dir := filepath.Join(s.Root, filesDir)
	if err := s.ensureDir(dir); err != nil {
		return "", err
	}
	buf, err := io.ReadAll(io.LimitReader(r, maxUpload+1))
	if err != nil {
		return "", err
	}
	if int64(len(buf)) > maxUpload {
		return "", ErrTooLarge
	}
	if len(buf) == 0 {
		return "", ErrBadFile
	}
	if strings.HasPrefix(ctype, "image/") && !strings.HasPrefix(http.DetectContentType(buf), "image/") {
		return "", ErrBadFile
	}
	stem := strings.TrimSuffix(base, ext)
	for i := 0; i < 1000; i++ {
		cand := base
		if i > 0 {
			cand = stem + "-" + strconv.Itoa(i) + ext
		}
		full := filepath.Join(dir, cand)
		if _, err := os.Lstat(full); errors.Is(err, fs.ErrNotExist) {
			if err := atomicWrite(full, buf); err != nil {
				return "", err
			}
			return cand, nil
		}
	}
	return "", ErrBadFile
}

// File 返回附件的真实路径与 Content-Type。
func (s *Store) File(name string) (string, string, error) {
	if strings.ContainsAny(name, `\/`) {
		return "", "", ErrInvalidPath
	}
	base, err := cleanFileName(name)
	if err != nil {
		return "", "", err
	}
	ctype, ok := allowedFiles[strings.ToLower(filepath.Ext(base))]
	if !ok {
		return "", "", ErrNotFound
	}
	full := filepath.Join(s.Root, filesDir, base)
	if !within(s.Root, full) {
		return "", "", ErrInvalidPath
	}
	real, err := s.resolveExisting(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", ErrNotFound
		}
		return "", "", err
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", ErrNotFound
	}
	return real, ctype, nil
}

func cleanFileName(name string) (string, error) {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "", ErrInvalidPath
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 140 {
		return "", ErrInvalidPath
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", ErrInvalidPath
		}
	}
	return name, nil
}

func sanitizeUploadName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	ext := strings.ToLower(filepath.Ext(name))
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	var b strings.Builder
	for _, r := range stem {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|#%`, r) {
			b.WriteRune('_')
			continue
		}
		b.WriteRune(r)
	}
	stem = strings.Trim(strings.TrimSpace(b.String()), ".")
	if stem == "" {
		stem = "file"
	}
	if r := []rune(stem); len(r) > 80 {
		stem = string(r[:80])
	}
	return stem + ext
}
