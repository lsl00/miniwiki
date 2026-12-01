package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestFirstH1(t *testing.T) {
	cases := []struct{ src, want string }{
		{"# 标题\n", "标题"},
		{"## 不是一级标题\n", ""},
		{"标题\n===\n", "标题"},
		{"```\n# 代码里的标题\n```\n# 真标题\n", "真标题"},
		{"> # 引用里的标题\n", ""},
		{"# **粗体** 与 `代码` 与 [链接](x)\n", "粗体 与 代码 与 链接"},
		{"正文\n# 后置标题\n", "后置标题"},
		{"", ""},
	}
	for _, c := range cases {
		if got := firstH1([]byte(c.src)); got != c.want {
			t.Errorf("firstH1(%q) = %q, want %q", c.src, got, c.want)
		}
	}
}

func TestSlugTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		{"  多  空格  ", "多 空格"},
		{`a/b:c*d?"e"`, "a-b-c-d-e"},
		{"#Hash%", "Hash"},
		{"_hidden", "hidden"},
		{"...", ""},
		{"", ""},
		{"a[b]c", "a-b-c"},
		{"C++ 指南", "C++ 指南"},
		{strings.Repeat("长", 130), strings.Repeat("长", 120)},
	}
	for _, c := range cases {
		if got := slugTitle(c.in); got != c.want {
			t.Errorf("slugTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSaveRenamesFileToH1(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/old", "# Old\n\n正文\n")
	write(t, h.store, "notes/linker", "# 链接\n\n[[Old]] 与 [old](old.md)\n")
	tok := h.warmup()

	resp, _ := h.post("/save", url.Values{
		"p":       {"notes/old"},
		"content": {"# 新标题\n\n正文\n"},
		"_csrf":   {tok},
	}, "")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /save = %d", resp.StatusCode)
	}
	if got, want := resp.Header.Get("Location"), pageHref("notes/新标题", ""); got != want {
		t.Fatalf("Location = %q, want %q", got, want)
	}
	if _, _, err := h.store.Read("notes/old"); err == nil {
		t.Error("旧文件 notes/old 仍然存在")
	}
	body, _, err := h.store.Read("notes/新标题")
	if err != nil || !strings.Contains(string(body), "正文") {
		t.Fatalf("新文件读取失败: %v", err)
	}

	linker, _, err := h.store.Read("notes/linker")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(linker), "[[notes/新标题]]") {
		t.Errorf("WikiLink 未更新: %s", linker)
	}
	if want := "(" + escapePath("新标题.md") + ")"; !strings.Contains(string(linker), want) {
		t.Errorf("Markdown 链接未更新为 %s: %s", want, linker)
	}
}

func TestSaveKeepsFilenameWithoutTitleChange(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/manual", "# 标题\n\n旧正文\n")
	tok := h.warmup()

	resp, _ := h.post("/save", url.Values{
		"p":       {"notes/manual"},
		"content": {"# 标题\n\n新正文\n"},
		"_csrf":   {tok},
	}, "")
	if loc := resp.Header.Get("Location"); loc != pageHref("notes/manual", "") {
		t.Fatalf("标题未变却改名: %q", loc)
	}
	if body, _, err := h.store.Read("notes/manual"); err != nil || !strings.Contains(string(body), "新正文") {
		t.Fatalf("内容未保存: %v", err)
	}
}

func TestSaveNewPageUsesTitle(t *testing.T) {
	h := newHarness(t, "")
	tok := h.warmup()

	resp, _ := h.post("/save", url.Values{
		"p":       {"notes/draft"},
		"content": {"# 草稿\n\n内容\n"},
		"_csrf":   {tok},
	}, "")
	if loc := resp.Header.Get("Location"); loc != pageHref("notes/草稿", "") {
		t.Fatalf("Location = %q", loc)
	}
	if _, _, err := h.store.Read("notes/草稿"); err != nil {
		t.Fatalf("未按标题创建文件: %v", err)
	}
}

func TestSaveTitleConflictKeepsFilename(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/已存在", "# 已存在\n")
	tok := h.warmup()

	resp, _ := h.post("/save", url.Values{
		"p":       {"notes/foo"},
		"content": {"# 已存在\n\n内容\n"},
		"_csrf":   {tok},
	}, "")
	want := pageHref("notes/foo", "") + "?rename=conflict"
	if loc := resp.Header.Get("Location"); loc != want {
		t.Fatalf("Location = %q, want %q", loc, want)
	}
	if _, _, err := h.store.Read("notes/foo"); err != nil {
		t.Fatalf("重名时内容未保存: %v", err)
	}
	if _, _, err := h.store.Read("notes/已存在"); err != nil {
		t.Fatalf("已有页面被覆盖: %v", err)
	}

	resp, body := h.get("/view/notes/foo?rename=conflict")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "文件名已存在") {
		t.Fatalf("未显示冲突提示: %d %s", resp.StatusCode, body)
	}
}

func TestManualRenameNotUndoneBySave(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/manual", "# 标题\n\n正文\n")
	if _, err := h.store.Rename("notes/manual", "notes/renamed"); err != nil {
		t.Fatal(err)
	}
	tok := h.warmup()

	resp, _ := h.post("/save", url.Values{
		"p":       {"notes/renamed"},
		"content": {"# 标题\n\n新正文\n"},
		"_csrf":   {tok},
	}, "")
	if loc := resp.Header.Get("Location"); loc != pageHref("notes/renamed", "") {
		t.Fatalf("手动重命名被保存覆盖: %q", loc)
	}
}

func TestHomePageNotRenamed(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "index", "# 首页\n")
	tok := h.warmup()

	resp, _ := h.post("/save", url.Values{
		"p":       {"index"},
		"content": {"# 新首页\n"},
		"_csrf":   {tok},
	}, "")
	if loc := resp.Header.Get("Location"); loc != pageHref("index", "") {
		t.Fatalf("首页被改名: %q", loc)
	}
}
