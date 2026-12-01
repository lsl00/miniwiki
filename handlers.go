package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

const (
	csrfCookie = "mw_csrf"
	maxBody    = maxUpload + (4 << 20)
)

type ctxKey int

const nonceKey ctxKey = iota

type Server struct {
	store *Store
	tmpl  map[string]*template.Template
	auth  string
}

type Base struct {
	Title   string
	Current string
	Tree    []*TreeNode
	CSRF    string
	Nonce   string
	Query   string
}

type viewPage struct {
	Base
	Page      *Page
	HTML      template.HTML
	Backlinks []*Page
	Notice    string
}

type editPage struct {
	Base
	ID      string
	Content string
	IsNew   bool
}

type searchPage struct {
	Base
	QLabel string
	Hits   []Hit
}

type renamePage struct {
	Base
	ID    string
	To    string
	Error string
}

type errorPage struct {
	Base
	Code   int
	Msg    string
	Create string
}

func NewServer(store *Store, auth string) (*Server, error) {
	funcs := template.FuncMap{
		"fmtTime": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
	}
	s := &Server{store: store, auth: auth, tmpl: map[string]*template.Template{}}
	for _, page := range []string{"view", "edit", "search", "home", "error", "rename"} {
		t, err := template.New("layout.html").Funcs(funcs).
			ParseFS(templateFS, "templates/layout.html", "templates/"+page+".html")
		if err != nil {
			return nil, fmt.Errorf("解析模板 %s: %w", page, err)
		}
		s.tmpl[page] = t
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleHome)
	mux.HandleFunc("GET /view", s.redirectHome)
	mux.HandleFunc("GET /view/{path...}", s.handleView)
	mux.HandleFunc("GET /edit", s.handleEdit)
	mux.HandleFunc("GET /edit/{path...}", s.handleEdit)
	mux.HandleFunc("GET /new", s.handleNew)
	mux.HandleFunc("GET /rename", s.handleRenameForm)
	mux.HandleFunc("GET /rename/{path...}", s.handleRenameForm)
	mux.HandleFunc("POST /rename", s.handleRename)
	mux.HandleFunc("GET /search", s.handleSearch)
	mux.HandleFunc("GET /files/{path...}", s.handleFile)
	mux.HandleFunc("POST /save", s.handleSave)
	mux.HandleFunc("POST /delete", s.handleDelete)
	mux.HandleFunc("POST /upload", s.handleUpload)
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	staticSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	staticHandler := http.FileServerFS(staticSub)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		staticHandler.ServeHTTP(w, r)
	})))

	var h http.Handler = mux
	h = s.csrfGuard(h)
	h = s.requireAuth(h)
	h = securityHeaders(h)
	h = limitBody(h)
	h = logRequests(h)
	return h
}

// ---------- 中间件 ----------

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := newNonce()
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'none'; script-src 'self' 'nonce-"+nonce+"'; style-src 'self'; "+
				"img-src 'self' data: https:; connect-src 'self'; form-action 'self'; "+
				"base-uri 'none'; frame-ancestors 'none'")
		ctx := context.WithValue(r.Context(), nonceKey, nonce)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func newNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "miniwiki"
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func nonceFrom(r *http.Request) string {
	v, _ := r.Context().Value(nonceKey).(string)
	return v
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	if s.auth == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		got := u + ":" + p
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.auth)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="MiniWiki", charset="UTF-8"`)
			http.Error(w, "需要认证", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// csrfGuard 对所有非安全方法做双提交 Cookie 校验。
func (s *Server) csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !s.csrfOK(r) {
			http.Error(w, "CSRF 校验失败", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) >= 20 {
		return c.Value
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	// 反向代理终止 TLS 时通过 X-Forwarded-Proto 判断是否给 Cookie 加 Secure。
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookie,
		Value:    tok,
		Path:     "/",
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	})
	return tok
}

func (s *Server) csrfOK(r *http.Request) bool {
	c, err := r.Cookie(csrfCookie)
	if err != nil || c.Value == "" {
		return false
	}
	tok := r.Header.Get("X-CSRF-Token")
	if tok == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err == nil {
			tok = r.PostForm.Get("_csrf")
		}
	}
	if tok == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(c.Value)) == 1
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 400 || r.Method != http.MethodGet {
			log.Printf("%s %s %d %s", r.Method, r.URL.Path, status, time.Since(start).Round(time.Millisecond))
		}
	})
}

// ---------- 渲染辅助 ----------

func (s *Server) render(w http.ResponseWriter, status int, page string, data any) {
	t, ok := s.tmpl[page]
	if !ok {
		http.Error(w, "模板不存在", http.StatusInternalServerError)
		return
	}
	var buf strings.Builder
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("渲染模板 %s: %v", page, err)
		http.Error(w, "内部错误", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, buf.String())
}

func (s *Server) base(w http.ResponseWriter, r *http.Request, snap *Snapshot, title, current string) Base {
	var tree []*TreeNode
	if snap != nil {
		tree = snap.Tree(current)
	}
	return Base{
		Title:   title,
		Current: current,
		Tree:    tree,
		CSRF:    s.csrfToken(w, r),
		Nonce:   nonceFrom(r),
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, code int, msg string, createID ...string) {
	if code >= 500 {
		log.Printf("错误 %d: %s %s", code, r.URL.Path, msg)
	}
	snap, _ := s.store.Snapshot()
	data := errorPage{
		Base: s.base(w, r, snap, "出错了", ""),
		Code: code,
		Msg:  msg,
	}
	if len(createID) > 0 && createID[0] != "" {
		data.Create = editHref(createID[0])
	}
	s.render(w, code, "error", data)
}

func requestPageID(r *http.Request) (string, error) {
	raw := r.PathValue("path")
	if raw == "" {
		raw = r.URL.Query().Get("p")
	}
	return cleanID(raw)
}

// ---------- 页面处理 ----------

func (s *Server) redirectHome(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	if id := snap.HomePageID(); id != "" {
		http.Redirect(w, r, pageHref(id, ""), http.StatusFound)
		return
	}
	s.render(w, http.StatusOK, "home", struct{ Base }{s.base(w, r, snap, "欢迎", "")})
}

func (s *Server) handleView(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	id, err := requestPageID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "页面路径不合法")
		return
	}
	lookup := newLinkResolver(snap.Pages, id)
	p, ok := snap.Pages[id]
	if !ok {
		if real, found := lookup.lookup(id); found {
			p, id, ok = snap.Pages[real], real, true
		}
	}
	if !ok {
		s.fail(w, r, http.StatusNotFound, "页面不存在："+id, id)
		return
	}
	html := renderMarkdown(p.Text, newLinkResolver(snap.Pages, id))
	notice := ""
	switch r.URL.Query().Get("rename") {
	case "conflict":
		notice = "标题对应的文件名已存在，已保留原文件名。可手动重命名后继续编辑。"
	case "error":
		notice = "自动重命名失败，已保留原文件名。"
	}
	s.render(w, http.StatusOK, "view", viewPage{
		Base:      s.base(w, r, snap, p.Title, id),
		Page:      p,
		HTML:      template.HTML(html),
		Backlinks: snap.Backlinks(id),
		Notice:    notice,
	})
}

func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	id, err := requestPageID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "页面路径不合法")
		return
	}
	p, ok := snap.Pages[id]
	if !ok {
		if real, found := newLinkResolver(snap.Pages, id).lookup(id); found {
			p, id, ok = snap.Pages[real], real, true
		}
	}
	content := ""
	if ok {
		content = string(p.Text)
	} else {
		p = &Page{ID: id, Title: extractTitle(id, nil)}
	}
	s.render(w, http.StatusOK, "edit", editPage{
		Base:    s.base(w, r, snap, p.Title, id),
		ID:      id,
		Content: content,
		IsNew:   !ok,
	})
}

func (s *Server) handleSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, http.StatusBadRequest, "表单解析失败")
		return
	}
	id := r.FormValue("p")
	content := normalizeContent(r.FormValue("content"))

	// 先取快照：用于判断标题是否变化，以及重命名后更新全站链接。
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	cid, err := s.store.Write(id, []byte(content))
	if err != nil {
		s.fail(w, r, errStatus(err), errText(err))
		return
	}

	target := renameTarget(cid, snap.Pages[cid], content)
	if target == "" {
		http.Redirect(w, r, pageHref(cid, ""), http.StatusSeeOther)
		return
	}

	// 快照取自写盘前：换成刚保存的正文，链接改写才不会用旧内容覆盖新内容。
	// 复制一份 Page，避免改动 Store 缓存中被其他请求共享的指针。
	if p := snap.Pages[cid]; p != nil {
		cp := *p
		cp.Text = []byte(content)
		snap.Pages[cid] = &cp
	} else {
		snap.Pages[cid] = &Page{ID: cid, Title: extractTitle(cid, []byte(content)), Text: []byte(content)}
	}

	moved, err := s.store.Rename(cid, target)
	if err != nil {
		code := "error"
		if errors.Is(err, ErrExists) {
			code = "conflict"
		}
		log.Printf("自动重命名 %s -> %s: %v", cid, target, err)
		http.Redirect(w, r, pageHref(cid, "")+"?rename="+code, http.StatusSeeOther)
		return
	}
	if err := rewriteAllLinks(s.store, snap, cid, moved); err != nil {
		log.Printf("自动重命名成功，但部分链接更新失败: %v", err)
	}
	http.Redirect(w, r, pageHref(moved, ""), http.StatusSeeOther)
}

// renameTarget 判断保存后文件名是否应跟随一级标题。
// 只在标题发生变化（或新建页面）时改名，避免手动重命名被下一次保存覆盖。
func renameTarget(cid string, old *Page, content string) string {
	h1 := firstH1([]byte(content))
	base := slugTitle(h1)
	if base == "" || base == path.Base(cid) {
		return ""
	}
	if old != nil && firstH1(old.Text) == h1 {
		return ""
	}
	dir := path.Dir(cid)
	// 根目录的 index/home/readme 是首页约定，改名会让 / 找不到首页。
	if dir == "." {
		switch strings.ToLower(cid) {
		case "index", "home", "readme":
			return ""
		}
	}
	return path.Join(dir, base)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, http.StatusBadRequest, "表单解析失败")
		return
	}
	if err := s.store.Delete(r.FormValue("p")); err != nil {
		s.fail(w, r, errStatus(err), errText(err))
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleNew(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	s.render(w, http.StatusOK, "home", struct{ Base }{s.base(w, r, snap, "新建页面", "")})
}

func (s *Server) handleRenameForm(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	id, err := requestPageID(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "页面路径不合法")
		return
	}
	p, ok := snap.Pages[id]
	if !ok {
		if real, found := newLinkResolver(snap.Pages, id).lookup(id); found {
			p, ok = snap.Pages[real], true
		}
	}
	if !ok {
		s.fail(w, r, http.StatusNotFound, "页面不存在："+id, id)
		return
	}
	s.render(w, http.StatusOK, "rename", renamePage{
		Base: s.base(w, r, snap, p.Title, p.ID),
		ID:   p.ID,
		To:   p.ID,
	})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, http.StatusBadRequest, "表单解析失败")
		return
	}
	oldID, err := cleanID(r.FormValue("p"))
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "页面路径不合法")
		return
	}
	p, ok := snap.Pages[oldID]
	if !ok {
		if real, found := newLinkResolver(snap.Pages, oldID).lookup(oldID); found {
			oldID, p, ok = real, snap.Pages[real], true
		}
	}
	if !ok {
		s.fail(w, r, http.StatusNotFound, "页面不存在："+oldID)
		return
	}

	to := strings.TrimSpace(r.FormValue("to"))
	newID, err := cleanID(to)
	if err != nil {
		s.renderRename(w, r, snap, p, to, http.StatusBadRequest, "新路径不合法")
		return
	}
	if newID == oldID {
		http.Redirect(w, r, pageHref(oldID, ""), http.StatusSeeOther)
		return
	}
	if real, found := newLinkResolver(snap.Pages, oldID).lookup(newID); found && real != oldID {
		s.renderRename(w, r, snap, p, to, http.StatusConflict, "目标页面已存在："+real)
		return
	}

	moved, err := s.store.Rename(oldID, newID)
	if err != nil {
		s.renderRename(w, r, snap, p, to, errStatus(err), errText(err))
		return
	}
	if err := rewriteAllLinks(s.store, snap, oldID, moved); err != nil {
		log.Printf("重命名成功，但部分链接更新失败: %v", err)
	}
	http.Redirect(w, r, pageHref(moved, ""), http.StatusSeeOther)
}

func (s *Server) renderRename(w http.ResponseWriter, r *http.Request, snap *Snapshot, p *Page, to string, code int, msg string) {
	s.render(w, code, "rename", renamePage{
		Base:  s.base(w, r, snap, "重命名", p.ID),
		ID:    p.ID,
		To:    to,
		Error: msg,
	})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	b := s.base(w, r, snap, "搜索", "")
	b.Query = q
	s.render(w, http.StatusOK, "search", searchPage{Base: b, QLabel: q, Hits: snap.Search(q)})
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload+(1<<20))
	if err := r.ParseMultipartForm(maxUpload); err != nil {
		code := http.StatusBadRequest
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			code = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "上传内容过大或格式错误", code)
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "缺少文件字段", http.StatusBadRequest)
		return
	}
	defer f.Close()
	name, err := s.store.SaveFile(hdr.Filename, f)
	if err != nil {
		http.Error(w, errText(err), errStatus(err))
		return
	}
	href := fileHref(name)
	alt := strings.NewReplacer("]", "", ")", "", "[", "", "(", "").Replace(name)
	markdown := "![" + alt + "](" + href + ")"
	if ctype, ok := allowedFiles[strings.ToLower(extOf(name))]; ok && !strings.HasPrefix(ctype, "image/") {
		markdown = "[" + alt + "](" + href + ")"
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(map[string]string{"name": name, "url": href, "markdown": markdown})
}

func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("path")
	real, ctype, err := s.store.File(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(real)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	disp := "attachment"
	if strings.HasPrefix(ctype, "image/") {
		disp = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// ---------- 小工具 ----------

func normalizeContent(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if s == "" || !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s
}

func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

func errStatus(err error) int {
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrInvalidPath):
		return http.StatusBadRequest
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrUnsupported):
		return http.StatusUnsupportedMediaType
	case errors.Is(err, ErrBadFile):
		return http.StatusBadRequest
	case errors.Is(err, ErrExists):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func errText(err error) string {
	switch {
	case errors.Is(err, ErrInvalidPath):
		return "路径不合法"
	case errors.Is(err, ErrNotFound):
		return "内容不存在"
	case errors.Is(err, ErrTooLarge):
		return "内容超出大小限制"
	case errors.Is(err, ErrUnsupported):
		return "不支持的文件类型"
	case errors.Is(err, ErrBadFile):
		return "文件内容无效"
	case errors.Is(err, ErrExists):
		return "目标已存在"
	default:
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return "内容超出大小限制"
		}
		log.Printf("操作失败: %v", err)
		return "操作失败，请查看服务端日志"
	}
}
