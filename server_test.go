package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type harness struct {
	t     *testing.T
	store *Store
	srv   *Server
	ts    *httptest.Server
	cli   *http.Client
}

func newHarness(t *testing.T, auth string) *harness {
	t.Helper()
	st := newTestStore(t)
	write(t, st, "index", "# 首页\n\n欢迎。\n")
	write(t, st, "notes/a", "# 页面 A\n\n[[index]]\n")

	srv, err := NewServer(st, auth)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &harness{
		t:     t,
		store: st,
		srv:   srv,
		ts:    ts,
		cli: &http.Client{
			Jar: jar,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (h *harness) do(req *http.Request) (*http.Response, string) {
	h.t.Helper()
	resp, err := h.cli.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func (h *harness) get(path string) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.ts.URL+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.do(req)
}

// post 发送表单；token 为空则不带 CSRF 头，但表单里仍可放 _csrf。
func (h *harness) post(path string, form url.Values, token string) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.ts.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if token != "" {
		req.Header.Set("X-CSRF-Token", token)
	}
	return h.do(req)
}

func (h *harness) csrf() string {
	h.t.Helper()
	u, err := url.Parse(h.ts.URL)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, c := range h.cli.Jar.Cookies(u) {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	return ""
}

// warmup 触发一次 GET，拿到 CSRF Cookie。
func (h *harness) warmup() string {
	h.t.Helper()
	resp, _ := h.get("/view/index")
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("warmup 状态 = %d", resp.StatusCode)
	}
	tok := h.csrf()
	if tok == "" {
		h.t.Fatal("未收到 CSRF Cookie")
	}
	return tok
}

func TestHTTPReadAndCreate(t *testing.T) {
	h := newHarness(t, "")

	resp, _ := h.get("/")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/view/index" {
		t.Fatalf("GET / = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, body := h.get("/view/index")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "首页") {
		t.Fatalf("GET /view/index = %d", resp.StatusCode)
	}

	tok := h.warmup()
	resp, _ = h.post("/save", url.Values{"p": {"笔记/Go 入门"}, "content": {"# Go 入门\n\n[[index]]\n"}, "_csrf": {tok}}, "")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/view/%E7%AC%94%E8%AE%B0/Go%20%E5%85%A5%E9%97%A8" {
		t.Fatalf("POST /save = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, body = h.get("/view/%E7%AC%94%E8%AE%B0/Go%20%E5%85%A5%E9%97%A8")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取新页面 = %d", resp.StatusCode)
	}
	if !strings.Contains(body, "Go 入门") || !strings.Contains(body, `href="/view/index"`) {
		t.Errorf("新页面内容不符合预期: %s", body)
	}

	// 反向链接出现在被链接页面
	_, body = h.get("/view/index")
	if !strings.Contains(body, "反向链接") || !strings.Contains(body, "Go 入门") {
		t.Errorf("首页缺少反向链接: %s", body)
	}

	// 删除
	resp, _ = h.post("/delete", url.Values{"p": {"笔记/Go 入门"}, "_csrf": {tok}}, "")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /delete = %d", resp.StatusCode)
	}
	resp, _ = h.get("/view/%E7%AC%94%E8%AE%B0/Go%20%E5%85%A5%E9%97%A8")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("删除后状态 = %d, want 404", resp.StatusCode)
	}
}

func TestCSRFProtection(t *testing.T) {
	h := newHarness(t, "")
	tok := h.warmup()

	// 无 token
	resp, _ := h.post("/save", url.Values{"p": {"x"}, "content": {"# x"}}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("缺少 CSRF = %d, want 403", resp.StatusCode)
	}
	if _, _, err := h.store.Read("x"); err == nil {
		t.Error("CSRF 失败的请求不应写入文件")
	}

	// 错误 token
	resp, _ = h.post("/save", url.Values{"p": {"x"}, "content": {"# x"}, "_csrf": {"wrong"}}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("错误 CSRF = %d, want 403", resp.StatusCode)
	}

	// 表单字段
	resp, _ = h.post("/save", url.Values{"p": {"x"}, "content": {"# x"}, "_csrf": {tok}}, "")
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("表单 CSRF = %d, want 303", resp.StatusCode)
	}

	// 请求头
	resp, _ = h.post("/save", url.Values{"p": {"y"}, "content": {"# y"}}, tok)
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("请求头 CSRF = %d, want 303", resp.StatusCode)
	}

	// 安全方法无需 token
	if resp, _ := h.get("/view/index"); resp.StatusCode != http.StatusOK {
		t.Errorf("GET 应无需 CSRF, got %d", resp.StatusCode)
	}

	// 方法限制
	if resp, _ := h.get("/save"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /save = %d, want 405", resp.StatusCode)
	}
}

func TestAuth(t *testing.T) {
	h := newHarness(t, "user:pass")

	if resp, _ := h.get("/view/index"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未认证请求 = %d, want 401", resp.StatusCode)
	} else if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Errorf("缺少 WWW-Authenticate 头")
	}

	basic := func(user, pass string) *http.Request {
		req, _ := http.NewRequest(http.MethodGet, h.ts.URL+"/view/index", nil)
		req.SetBasicAuth(user, pass)
		return req
	}
	if resp, _ := h.do(basic("user", "wrong")); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("错误密码 = %d, want 401", resp.StatusCode)
	}
	if resp, body := h.do(basic("user", "pass")); resp.StatusCode != http.StatusOK || !strings.Contains(body, "首页") {
		t.Errorf("正确密码 = %d", resp.StatusCode)
	}
}

func TestPathTraversalOverHTTP(t *testing.T) {
	h := newHarness(t, "")
	paths := []string{
		"/view/..%2f..%2fetc%2fpasswd",
		"/view/%2e%2e/%2e%2e/etc/passwd",
		"/view/notes%2f..%2f..%2fetc%2fpasswd",
		"/files/..%2f..%2fetc%2fpasswd",
		"/edit/..%2f..%2fetc%2fpasswd",
	}
	for _, p := range paths {
		resp, body := h.get(p)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("%s 返回 200", p)
		}
		if strings.Contains(body, "root:") {
			t.Errorf("%s 泄漏了系统文件", p)
		}
	}
}

func TestUploadHTTP(t *testing.T) {
	h := newHarness(t, "")
	tok := h.warmup()

	var png bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	if err := pngEncode(&png, img); err != nil {
		t.Fatal(err)
	}

	upload := func(filename string, data []byte, token string) (*http.Response, string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(data)
		mw.Close()
		req, err := http.NewRequest(http.MethodPost, h.ts.URL+"/upload", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if token != "" {
			req.Header.Set("X-CSRF-Token", token)
		}
		return h.do(req)
	}

	if resp, _ := upload("a.png", png.Bytes(), ""); resp.StatusCode != http.StatusForbidden {
		t.Errorf("无 CSRF 上传 = %d, want 403", resp.StatusCode)
	}

	resp, body := upload("图 1.png", png.Bytes(), tok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("上传 = %d %s", resp.StatusCode, body)
	}
	var info map[string]string
	if err := json.Unmarshal([]byte(body), &info); err != nil {
		t.Fatalf("JSON: %v (%s)", err, body)
	}
	if info["markdown"] == "" || !strings.HasPrefix(info["url"], "/files/") {
		t.Errorf("上传响应 = %v", info)
	}

	resp, body = h.get(info["url"])
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Errorf("附件读取 = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("附件缺少 nosniff")
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("附件缺少 sandbox CSP")
	}

	if resp, _ := upload("evil.html", []byte("<script>"), tok); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("html 上传 = %d, want 415", resp.StatusCode)
	}
	if resp, _ := upload("fake.png", []byte("<script>"), tok); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("伪装 png = %d, want 400", resp.StatusCode)
	}
}

func pngEncode(w io.Writer, img image.Image) error {
	return png.Encode(w, img)
}

func TestSecurityHeaders(t *testing.T) {
	h := newHarness(t, "")
	h.warmup()

	resp, _ := h.get("/view/index")
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src *", "'unsafe-inline'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP 缺少 %q: %s", want, csp)
		}
	}
	if resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Errorf("缺少 X-Frame-Options")
	}

	// 静态资源
	resp, _ = h.get("/static/style.css")
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/css") {
		t.Errorf("静态资源 = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// 404 页面提供创建入口
	resp, body := h.get("/view/no-such-page")
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "/edit/no-such-page") {
		t.Errorf("404 页面缺少创建链接: %d", resp.StatusCode)
	}
}

func TestHomeFallback(t *testing.T) {
	st := newTestStore(t)
	write(t, st, "zeta", "# Zeta\n")
	write(t, st, "alpha", "# Alpha\n")
	srv, err := NewServer(st, "")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	cli := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cli.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/view/alpha" {
		t.Errorf("首页回退 = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestActivity(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/a", "# Alpha\n\n[[未写#第一节|别名]] [[未写]] [[index]]\n")
	write(t, h.store, "notes/b", "# Beta\n\n[[未写]] [[另一页]] `[[代码示例]]`\n")
	for i, id := range []string{"index", "notes/a", "notes/b"} {
		stamp := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(filepath.Join(h.store.Root, id+".md"), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	resp, body := h.get("/activity")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activity 状态 = %d", resp.StatusCode)
	}
	_, content, _ := strings.Cut(body, `<main class="content">`)
	recent, wanted, _ := strings.Cut(content, `<h2 id="wanted-heading">`)
	if a, b := strings.Index(recent, ">Alpha</a>"), strings.Index(recent, ">Beta</a>"); b < 0 || a <= b {
		t.Errorf("最近修改应按文件修改时间倒序：%s", recent)
	}
	first, second := strings.Index(wanted, ">notes/未写</a>"), strings.Index(wanted, ">notes/另一页</a>")
	if first < 0 || second <= first || !strings.Contains(wanted, "2 篇页面引用") ||
		!strings.Contains(wanted, ">Alpha</a>") || !strings.Contains(wanted, ">Beta</a>") ||
		strings.Contains(wanted, "代码示例") || strings.Contains(wanted, "/edit/index") {
		t.Errorf("待写页应按引用来源数排序，每个来源只统计一次：%s", wanted)
	}
	write(t, h.store, "notes/未写", "# 已写完\n")
	_, body = h.get("/activity")
	if strings.Contains(body, ">notes/未写</a>") {
		t.Error("创建页面后应从待写榜移除")
	}
}

func TestPageInfo(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/ref", "# 备份指南\n\n页面摘要。\n\n## 恢复\n\n第一节说明。\n\n## 恢复\n\n第二节说明。\n\n<script>rawHTML()</script>\n\n## 下一节\n\n后续说明。\n")
	resp, body := h.get("/api/page-info?" + url.Values{"from": {"notes/a"}, "ref": {"备份指南"}}.Encode())
	var outline pageInfo
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &outline) != nil ||
		len(outline.Headings) != 4 || outline.Headings[2].ID != "恢复-1" {
		t.Fatalf("章节补全 = %d %s", resp.StatusCode, body)
	}
	resp, body = h.get("/api/page-info?" + url.Values{"p": {"notes/ref"}, "section": {"恢复-1"}}.Encode())
	var preview pageInfo
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &preview) != nil ||
		preview.Title != "恢复" || preview.Excerpt != "第二节说明。" {
		t.Errorf("章节预览 = %d %s", resp.StatusCode, body)
	}
	resp, body = h.get("/api/page-info?p=notes/ref")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "页面摘要。") || strings.Contains(body, "rawHTML()") {
		t.Errorf("首页预览 = %d %s", resp.StatusCode, body)
	}
}

func TestDraftSaveAcknowledgement(t *testing.T) {
	h := newHarness(t, "")
	token := h.warmup()
	draft := "0123456789abcdef0123456789abcdef"
	resp, _ := h.post("/save", url.Values{"p": {"notes/draft"}, "content": {"# Finished\n"}, "draft": {draft}}, token)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/view/notes/Finished?savedDraft="+draft {
		t.Errorf("保存并改名后应确认草稿，得到 %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = h.post("/save", url.Values{"p": {"../invalid"}, "content": {"# Failed\n"}, "draft": {draft}}, token)
	if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" {
		t.Errorf("保存失败时不应确认草稿，得到 %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestNonLoopbackRequiresAuth(t *testing.T) {
	// 通过直接调用 isLoopbackAddr 验证监听保护逻辑
	cases := map[string]bool{
		"127.0.0.1:8787":    true,
		"[::1]:8787":        true,
		"localhost:8787":    true,
		"0.0.0.0:8787":      false,
		":8787":             false,
		"192.168.1.10:8787": false,
		"example.com:80":    false,
	}
	for addr, want := range cases {
		if got := isLoopbackAddr(addr); got != want {
			t.Errorf("isLoopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestEditAndNewPages(t *testing.T) {
	h := newHarness(t, "")

	resp, body := h.get("/new")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `name="p"`) {
		t.Errorf("GET /new = %d", resp.StatusCode)
	}

	resp, body = h.get("/edit/notes/a")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "editor-form") || !strings.Contains(body, "# 页面 A") {
		t.Errorf("编辑页内容缺失: %d", resp.StatusCode)
	}

	// 通过查询参数访问不存在的页面 → 新建模式
	resp, body = h.get("/edit?p=notes/brand-new")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "新建页面") {
		t.Errorf("新建页面 = %d", resp.StatusCode)
	}
	if strings.Contains(body, `value="/view/notes/brand-new"`) {
		t.Errorf("新建页面不应出现查看链接")
	}
}
