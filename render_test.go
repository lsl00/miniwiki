package main

import (
	"strings"
	"testing"
)

func testPages(ids ...string) map[string]*Page {
	pages := map[string]*Page{}
	for _, id := range ids {
		pages[id] = &Page{ID: id, Title: id}
	}
	return pages
}

func renderFor(t *testing.T, current, src string, ids ...string) string {
	t.Helper()
	return renderMarkdown([]byte(src), newLinkResolver(testPages(ids...), current))
}

func TestWikiLinks(t *testing.T) {
	html := renderFor(t, "notes/a", `链接 [[target]]，别名 [[target|显示文字]]，锚点 [[target#sec]]，锚点别名 [[target#sec|锚点文字]]，缺失 [[missing]]。`, "notes/a", "target")
	for _, want := range []string{
		`<a href="/view/target">target</a>`,
		`<a href="/view/target">显示文字</a>`,
		`<a href="/view/target#sec">target</a>`,
		`<a href="/view/target#sec">锚点文字</a>`,
		`<a href="/edit/notes/missing" class="missing">missing</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("缺少 %s\n输出: %s", want, html)
		}
	}

	// 中文锚点需要 URL 编码，且保留在链接目标上
	anchor := renderFor(t, "notes/a", "[[target#小节]]", "notes/a", "target")
	wantAnchor := `<a href="` + pageHref("target", "小节") + `">target</a>`
	if !strings.Contains(anchor, wantAnchor) {
		t.Errorf("中文锚点未保留: %s", anchor)
	}

	// 代码中的 [[...]] 不应被转换
	code := renderFor(t, "", "`[[target]]`\n\n```\n[[target]]\n```\n", "target")
	if strings.Contains(code, `<a href`) {
		t.Errorf("代码块中的 WikiLink 不应渲染为链接: %s", code)
	}
	if !strings.Contains(code, "[[target]]") {
		t.Errorf("代码内容丢失: %s", code)
	}

	// 路径、文件名、标题都能解析
	pages := testPages("notes/go-tips")
	pages["notes/go-tips"].Title = "Go Tips"
	html = renderMarkdown([]byte("[[Go Tips]] [[go-tips]] [[notes/go-tips]]"), newLinkResolver(pages, ""))
	if got := strings.Count(html, `href="/view/notes/go-tips"`); got != 3 {
		t.Errorf("WikiLink 解析失败(%d): %s", got, html)
	}
}

func TestDocLinkRewrite(t *testing.T) {
	html := renderFor(t, "notes/a",
		`[相对](b.md) [上级](../index.md) [已存在](/view/index) [外部](https://example.com) [锚点](b.md#sec)`,
		"index", "notes/a", "notes/b")
	for _, want := range []string{
		`href="/view/notes/b"`,
		`href="/view/index"`,
		`href="https://example.com"`,
		`href="/view/notes/b#sec"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("缺少 %s\n输出: %s", want, html)
		}
	}

	// 不存在的页面链接指向编辑页
	html = renderFor(t, "notes/a", `[新建](new.md)`, "notes/a")
	if !strings.Contains(html, `href="/edit/notes/new" class="missing"`) {
		t.Errorf("缺失链接未标记: %s", html)
	}
}

func TestRawHTMLIsFullyOpen(t *testing.T) {
	src := "# 标题\n\n<script>alert(1)</script>\n\n" +
		"<img src=x onerror=alert(1)>\n\n" +
		"[点我](javascript:alert(1))\n\n" +
		"<a href=\"javascript:alert(1)\">x</a>\n\n" +
		"![图片](javascript:alert(1))\n"
	html := renderFor(t, "", src)
	for _, want := range []string{"<script>alert(1)</script>", "onerror=alert(1)", "javascript:"} {
		if !strings.Contains(html, want) {
			t.Errorf("原始 HTML 未透传 %q: %s", want, html)
		}
	}
	if strings.Contains(html, "raw HTML omitted") {
		t.Errorf("原始 HTML 仍被丢弃: %s", html)
	}
}

func TestWikiLinkLabelEscaped(t *testing.T) {
	html := renderFor(t, "", `[[target|<img src=x onerror=alert(1)>]]`, "target")
	if strings.Contains(html, "<img") {
		t.Errorf("别名未转义: %s", html)
	}
}

func TestMarkdownFeatures(t *testing.T) {
	html := renderFor(t, "", "# 标题\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n- [x] 完成\n\n~~删除~~\n")
	for _, want := range []string{"<table>", "<del>", `type="checkbox"`, `id="`} {
		if !strings.Contains(html, want) {
			t.Errorf("缺少 %s: %s", want, html)
		}
	}
}

func TestSplitWiki(t *testing.T) {
	cases := []struct {
		in, ref, label, frag string
		ok                   bool
	}{
		{"A", "A", "A", "", true},
		{"A#sec", "A", "A", "sec", true},
		{"A#sec|B", "A", "B", "sec", true},
		{"A|B#sec", "A", "B#sec", "", true},
		{" A # sec | B ", "A", "B", "sec", true},
		{"A#", "A", "A", "", true},
		{"#sec", "", "", "", false},
	}
	for _, c := range cases {
		ref, label, frag, ok := splitWiki(c.in)
		if ok != c.ok || ref != c.ref || label != c.label || frag != c.frag {
			t.Errorf("splitWiki(%q) = (%q,%q,%q,%v), want (%q,%q,%q,%v)",
				c.in, ref, label, frag, ok, c.ref, c.label, c.frag, c.ok)
		}
	}
}

func TestSplitWikiTarget(t *testing.T) {
	cases := []struct {
		in, ref, label string
		ok             bool
	}{
		{"A", "A", "A", true},
		{"A|B", "A", "B", true},
		{" A | B ", "A", "B", true},
		{"A#sec", "A", "A", true},
		{"A|", "A", "A", true},
		{"", "", "", false},
		{"#only", "", "", false},
	}
	for _, c := range cases {
		ref, label, ok := splitWikiTarget(c.in)
		if ok != c.ok || ref != c.ref || label != c.label {
			t.Errorf("splitWikiTarget(%q) = (%q,%q,%v), want (%q,%q,%v)",
				c.in, ref, label, ok, c.ref, c.label, c.ok)
		}
	}
}

func TestHeadingIDsKeepUnicode(t *testing.T) {
	html := renderFor(t, "", "## 开始写作\n\n## 开始写作\n\n## Hello World\n")
	for _, want := range []string{`id="开始写作"`, `id="开始写作-1"`, `id="hello-world"`} {
		if !strings.Contains(html, want) {
			t.Errorf("标题锚点缺少 %s:\n%s", want, html)
		}
	}
}
