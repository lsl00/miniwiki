package main

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pageSet(contents map[string]string) map[string]*Page {
	pages := make(map[string]*Page, len(contents))
	for id, c := range contents {
		pages[id] = &Page{ID: id, Title: extractTitle(id, []byte(c)), Text: []byte(c)}
	}
	return pages
}

func TestRelPathFrom(t *testing.T) {
	cases := []struct{ from, target, want string }{
		{"notes/a", "notes/b", "b"},
		{"notes/a", "index", "../index"},
		{"index", "notes/b", "notes/b"},
		{"a/b/c", "a/d", "../d"},
		{"a/b/c", "a/b/d", "d"},
		{"a", "a", "a"},
		{"deep/a", "notes/b", "../notes/b"},
	}
	for _, c := range cases {
		if got := relPathFrom(c.from, c.target); got != c.want {
			t.Errorf("relPathFrom(%q, %q) = %q, want %q", c.from, c.target, got, c.want)
		}
	}
}

func TestRewriteLinks(t *testing.T) {
	content := "# B\n\n" +
		"[[a]] [[Page A|别名]] [[a#小节]]\n\n" +
		"[相对](a.md) [路由](/view/notes/a) [编辑](/edit/notes/a)\n" +
		"[带标题](a.md \"标题\") [尖括号](<a.md>)\n" +
		"[无关](index.md) [外部](https://example.com) ![图](a.md)\n\n" +
		"[ref]: a.md\n[r2]: a.md \"T\"\n\n" +
		"```\n[[a]] [相对](a.md)\n```\n\n" +
		"    [[a]] [缩进](a.md)\n\n" +
		"行内 `[[a]] [相对](a.md)` 结束\n"
	pages := pageSet(map[string]string{
		"index":   "# 首页\n",
		"notes/a": "# Page A\n",
		"notes/b": content,
	})

	out, changed := rewriteLinks([]byte(content), "notes/b", "notes/b", "notes/a", "archive/a", newLinkResolver(pages, "notes/b"))
	if !changed {
		t.Fatal("应发生改写")
	}
	s := string(out)
	wants := []string{
		"[[archive/a]]",
		"[[archive/a|别名]]",
		"[[archive/a#小节]]",
		"(../archive/a.md)",
		"(/view/archive/a)",
		"(/edit/archive/a)",
		"(../archive/a.md \"标题\")",
		"(<../archive/a.md>)",
		"[ref]: ../archive/a.md",
		"[r2]: ../archive/a.md \"T\"",
		"(index.md)",
		"(https://example.com)",
		"![图](a.md)",
		"```\n[[a]] [相对](a.md)\n```",
		"    [[a]] [缩进](a.md)",
		"`[[a]] [相对](a.md)`",
	}
	for _, want := range wants {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %q\n---\n%s", want, s)
		}
	}
	if strings.Contains(s, "/view/notes/a") || strings.Contains(s, "[[notes/a") {
		t.Errorf("旧链接未清理:\n%s", s)
	}
}

func TestRewriteLinksForMovedPage(t *testing.T) {
	content := "# A\n\n[[a]] [同级](b.md) [上级](../index.md) [路由](/view/index)\n"
	pages := pageSet(map[string]string{
		"notes/a": content,
		"notes/b": "# B\n",
		"index":   "# Home\n",
	})
	out, changed := rewriteLinks([]byte(content), "notes/a", "deep/a", "notes/a", "deep/a", newLinkResolver(pages, "notes/a"))
	if !changed {
		t.Fatal("页面移动后应重算相对链接")
	}
	s := string(out)
	for _, want := range []string{"[[deep/a]]", "(../notes/b.md)", "(../index.md)", "(/view/index)"} {
		if !strings.Contains(s, want) {
			t.Errorf("缺少 %q\n---\n%s", want, s)
		}
	}
}

func TestRewriteLinksNoop(t *testing.T) {
	pages := pageSet(map[string]string{
		"notes/a": "# A\n",
		"notes/b": "# B\n",
		"notes/x": "# X\n",
	})
	out, changed := rewriteLinks([]byte("[b](b.md) [[b]]\n"), "notes/a", "notes/a", "notes/x", "notes/y", newLinkResolver(pages, "notes/a"))
	if changed {
		t.Errorf("无关页面不应被改写: %s", out)
	}
}

func TestStoreRename(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "notes/a", "# A\n")
	write(t, s, "notes/keep", "# K\n")

	moved, err := s.Rename("notes/a", "archive/2024/a")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if moved != "archive/2024/a" {
		t.Errorf("moved = %q", moved)
	}
	if _, _, err := s.Read("notes/a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("旧页面仍存在: %v", err)
	}
	b, _, err := s.Read("archive/2024/a")
	if err != nil || string(b) != "# A\n" {
		t.Fatalf("新页面读取失败: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, "notes")); err != nil {
		t.Errorf("notes 目录仍应存在（还有 keep）: %v", err)
	}

	if _, err := s.Rename("notes/keep", "archive/2024/a"); !errors.Is(err, ErrExists) {
		t.Errorf("重命名到已存在页面 = %v, want ErrExists", err)
	}
	if _, err := s.Rename("archive/2024/a", "../evil"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("非法目标 = %v, want ErrInvalidPath", err)
	}
	if _, err := s.Rename("missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("源页面不存在 = %v, want ErrNotFound", err)
	}
}

func TestStoreRenamePrunesEmptyDirsAndRejectsSymlinkTarget(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	s, err := NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	write(t, s, "solo/page", "# P\n")
	if _, err := s.Rename("solo/page", "other/place"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "solo")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("空目录未被清理: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	write(t, s, "target", "# T\n")
	if _, err := s.Rename("target", "link/evil"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("通过符号链接目录重命名 = %v, want ErrInvalidPath", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.md")); !errors.Is(err, os.ErrNotExist) {
		t.Error("文件逃逸到了数据目录之外")
	}
}

func TestRenameHTTP(t *testing.T) {
	h := newHarness(t, "")
	write(t, h.store, "notes/a", "# 页面 A\n\n[[index]]\n")
	write(t, h.store, "notes/b", "# B\n\n[[a]] 与 [相对](a.md)\n")
	write(t, h.store, "notes/self", "# Self\n\n[同级](b.md)\n")
	tok := h.warmup()

	resp, _ := h.post("/rename", url.Values{"p": {"notes/a"}, "to": {"archive/2024/a"}, "_csrf": {tok}}, "")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/view/archive/2024/a" {
		t.Fatalf("重命名 = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := h.get("/view/notes/a"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("旧路径 = %d, want 404", resp.StatusCode)
	}
	resp, body := h.get("/view/archive/2024/a")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "页面 A") {
		t.Fatalf("新路径 = %d", resp.StatusCode)
	}
	if !strings.Contains(body, "反向链接") {
		t.Errorf("重命名后反向链接丢失")
	}

	// 入链被更新
	_, body = h.get("/view/notes/b")
	if !strings.Contains(body, `href="/view/archive/2024/a"`) {
		t.Errorf("WikiLink 未更新: %s", body)
	}
	if strings.Contains(body, `href="/view/notes/a"`) {
		t.Errorf("仍存在旧链接: %s", body)
	}

	// 被移动页面内部的相对链接被重算
	resp, _ = h.post("/rename", url.Values{"p": {"notes/self"}, "to": {"deep/self"}, "_csrf": {tok}}, "")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("移动页面 = %d", resp.StatusCode)
	}
	raw, _, err := h.store.Read("deep/self")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "(../notes/b.md)") {
		t.Errorf("被移动页面的相对链接未重算: %s", raw)
	}

	// CSRF
	resp, _ = h.post("/rename", url.Values{"p": {"notes/b"}, "to": {"x"}}, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("无 CSRF 重命名 = %d, want 403", resp.StatusCode)
	}

	// 目标已存在
	write(t, h.store, "taken", "# Taken\n")
	resp, body = h.post("/rename", url.Values{"p": {"notes/b"}, "to": {"taken"}, "_csrf": {tok}}, "")
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "目标页面已存在") {
		t.Errorf("冲突 = %d", resp.StatusCode)
	}
	if _, _, err := h.store.Read("notes/b"); err != nil {
		t.Errorf("冲突时源页面不应被移动: %v", err)
	}

	// 查看页提供重命名入口
	_, body = h.get("/view/notes/b")
	if !strings.Contains(body, "/rename/notes/b") {
		t.Errorf("查看页缺少重命名入口")
	}

	// 表单页
	resp, body = h.get("/rename/notes/b")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `name="to"`) || !strings.Contains(body, "重命名") {
		t.Errorf("重命名表单 = %d", resp.StatusCode)
	}
}
