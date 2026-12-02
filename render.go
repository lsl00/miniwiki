package main

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// refParser 仅用于静态分析（提取链接），不产生 HTML。
var refParser = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(
		parser.WithAutoHeadingID(),
		parser.WithInlineParsers(util.Prioritized(&wikiParser{mark: true}, 100)),
	),
).Parser()

// splitWiki 解析 [[目标#锚点|别名]]；ref 已去掉锚点，frag 为锚点文本。
func splitWiki(raw string) (ref, label, frag string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", false
	}
	ref = raw
	if i := strings.IndexByte(raw, '|'); i >= 0 {
		ref = strings.TrimSpace(raw[:i])
		label = strings.TrimSpace(raw[i+1:])
	}
	if j := strings.IndexByte(ref, '#'); j >= 0 {
		frag = strings.TrimSpace(ref[j+1:])
		ref = strings.TrimSpace(ref[:j])
	}
	if ref == "" {
		return "", "", "", false
	}
	if label == "" {
		label = ref
	}
	return ref, label, frag, true
}

// splitWikiTarget 保持旧接口：只关心目标与别名。
func splitWikiTarget(raw string) (ref, label string, ok bool) {
	ref, label, _, ok = splitWiki(raw)
	return
}

// wikiRef 读取 wikiParser 在链接节点上留下的原始目标。
func wikiRef(n ast.Node) (string, bool) {
	for _, a := range n.Attributes() {
		if !bytes.Equal(a.Name, []byte("data-wiki")) {
			continue
		}
		switch v := a.Value.(type) {
		case []byte:
			return string(v), true
		case string:
			return v, true
		}
	}
	return "", false
}

func pageHref(id, frag string) string {
	u := url.URL{Path: "/view/" + id}
	if frag != "" {
		u.Fragment = frag
	}
	return u.String()
}

func editHref(id string) string {
	return (&url.URL{Path: "/edit/" + id}).String()
}

func fileHref(name string) string {
	return (&url.URL{Path: "/files/" + name}).String()
}

// docRef 把 Markdown 链接目标解析为页面 ID。
// 支持相对 .md 链接以及本站 /view/、/edit/ 链接；外部链接返回 false。
func docRef(from, dest string) (id, frag string, ok bool) {
	dest = strings.TrimSpace(dest)
	if dest == "" || strings.HasPrefix(dest, "#") {
		return "", "", false
	}
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "", "", false
	}
	p := u.Path
	if p == "" {
		return "", "", false
	}
	switch {
	case strings.HasPrefix(p, "/view/"):
		id = strings.TrimPrefix(p, "/view/")
	case strings.HasPrefix(p, "/edit/"):
		id = strings.TrimPrefix(p, "/edit/")
	case strings.HasPrefix(p, "/"):
		return "", "", false
	default:
		if !strings.HasSuffix(strings.ToLower(p), mdExt) {
			return "", "", false
		}
		id = path.Join(path.Dir(from), p)
	}
	if cid, err := cleanID(id); err == nil {
		return cid, u.Fragment, true
	}
	return "", "", false
}

// LinkResolver 在“全部页面”的上下文中解析链接。
type LinkResolver struct {
	current string
	pages   map[string]*Page
	ids     map[string]string   // 小写 ID -> 真实 ID
	bases   map[string][]string // 小写文件名 -> 页面 ID
	titles  map[string][]string // 小写标题 -> 页面 ID
}

func newLinkResolver(pages map[string]*Page, current string) *LinkResolver {
	lr := &LinkResolver{
		current: current,
		pages:   pages,
		ids:     make(map[string]string, len(pages)),
		bases:   make(map[string][]string, len(pages)),
		titles:  make(map[string][]string, len(pages)),
	}
	for id, p := range pages {
		key := strings.ToLower(id)
		if old := lr.ids[key]; old == "" || id < old {
			lr.ids[key] = id
		}
		b := strings.ToLower(path.Base(id))
		lr.bases[b] = append(lr.bases[b], id)
		if t := strings.ToLower(strings.TrimSpace(p.Title)); t != "" {
			lr.titles[t] = append(lr.titles[t], id)
		}
	}
	return lr
}

func (lr *LinkResolver) lookup(id string) (string, bool) {
	id = strings.TrimSpace(id)
	if strings.HasSuffix(strings.ToLower(id), mdExt) {
		id = id[:len(id)-len(mdExt)]
	}
	if id == "" {
		return "", false
	}
	if _, ok := lr.pages[id]; ok {
		return id, true
	}
	real, ok := lr.ids[strings.ToLower(id)]
	return real, ok
}

// wikiTarget 解析 [[...]] 目标：先按路径，再按文件名唯一匹配。
func (lr *LinkResolver) wikiTarget(from, name string) (string, bool) {
	ref, _, ok := splitWikiTarget(name)
	if !ok {
		return "", false
	}
	ref = strings.ReplaceAll(ref, "\\", "/")
	cands := []string{path.Clean(ref), path.Join(path.Dir(from), ref)}
	for _, c := range cands {
		if id, ok := lr.lookup(c); ok {
			return id, true
		}
	}
	key := strings.ToLower(path.Base(ref))
	if ids := lr.bases[key]; len(ids) == 1 {
		return ids[0], true
	}
	if ids := lr.titles[strings.ToLower(ref)]; len(ids) == 1 {
		return ids[0], true
	}
	return "", false
}

// Doc 改写普通 Markdown 链接；页面不存在时指向编辑页并标记 missing。
func (lr *LinkResolver) Doc(dest string) (href string, missing bool, ok bool) {
	id, frag, ok := docRef(lr.current, dest)
	if !ok {
		return "", false, false
	}
	if real, exists := lr.lookup(id); exists {
		return pageHref(real, frag), false, true
	}
	return editHref(id), true, true
}

func renderMarkdown(src []byte, lr *LinkResolver) string {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		// 完全放开原始 HTML（含内联脚本、事件处理器与 javascript: 链接）。
		goldmark.WithRendererOptions(html.WithUnsafe()),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			// 优先级需低于内置链接解析器（200），才能优先识别 [[...]]。
			parser.WithInlineParsers(util.Prioritized(&wikiParser{lr: lr}, 100)),
			parser.WithASTTransformers(util.Prioritized(&docLinkTransformer{lr: lr}, 100)),
		),
	)
	ctx := parser.NewContext(parser.WithIDs(newHeadingIDs()))
	doc := md.Parser().Parse(text.NewReader(src), parser.WithContext(ctx))
	var buf bytes.Buffer
	if err := md.Renderer().Render(&buf, src, doc); err != nil {
		return "<p>Markdown 渲染失败。</p>"
	}
	return buf.String()
}

// headingIDs 生成保留中文等 Unicode 字母的标题锚点，便于目录与页内跳转。
// 去重规则与 goldmark 默认实现一致（foo、foo-1、foo-2…）。
type headingIDs struct {
	used map[string]bool
}

func newHeadingIDs() *headingIDs {
	return &headingIDs{used: map[string]bool{}}
}

func (s *headingIDs) Generate(value []byte, kind ast.NodeKind) []byte {
	var b strings.Builder
	for _, r := range string(bytes.TrimSpace(value)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		case unicode.IsSpace(r) || r == '-' || r == '_':
			b.WriteByte('-')
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		if kind == ast.KindHeading {
			id = "heading"
		} else {
			id = "id"
		}
	}
	base := id
	for i := 1; s.used[id]; i++ {
		id = fmt.Sprintf("%s-%d", base, i)
	}
	s.used[id] = true
	return []byte(id)
}

func (s *headingIDs) Put(value []byte) {
	s.used[string(value)] = true
}

// wikiParser 把 [[页面]] / [[页面|别名]] 解析成链接节点。
type wikiParser struct {
	lr   *LinkResolver
	mark bool // 仅静态分析时需要留下原始目标
}

func (p *wikiParser) Trigger() []byte { return []byte{'['} }

func (p *wikiParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if len(line) < 5 || line[1] != '[' {
		return nil
	}
	end := bytes.Index(line, []byte("]]"))
	if end < 3 {
		return nil
	}
	raw := line[2:end]
	if bytes.ContainsAny(raw, "[]") {
		return nil
	}
	ref, label, frag, ok := splitWiki(string(raw))
	if !ok {
		return nil
	}
	link := ast.NewLink()
	if p.mark {
		link.SetAttributeString("data-wiki", []byte(ref))
	}
	if p.lr != nil {
		if id, found := p.lr.wikiTarget(p.lr.current, ref); found {
			link.Destination = []byte(pageHref(id, frag))
		} else {
			id, err := guessedID(p.lr.current, ref)
			if err != nil {
				id = "new-page"
			}
			link.Destination = []byte(editHref(id))
			link.SetAttributeString("class", []byte("missing"))
		}
	}
	link.AppendChild(link, ast.NewString([]byte(label)))
	block.Advance(end + 2)
	return link
}

// docLinkTransformer 把指向 .md 或本站路由的链接改写到 /view/ 或 /edit/。
type docLinkTransformer struct {
	lr *LinkResolver
}

func (t *docLinkTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if l, ok := n.(*ast.Link); ok {
				if href, missing, ok := t.lr.Doc(string(l.Destination)); ok {
					l.Destination = []byte(href)
					if missing {
						l.SetAttributeString("class", []byte("missing"))
					}
				}
			}
		}
		return ast.WalkContinue, nil
	})
}

// guessedID 为尚不存在的 WikiLink 猜测一个可创建的页面 ID。
func guessedID(from, ref string) (string, error) {
	ref = strings.ReplaceAll(ref, "\\", "/")
	return cleanID(path.Join(path.Dir(from), ref))
}
