package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s
}

func write(t *testing.T, s *Store, id, content string) {
	t.Helper()
	if _, err := s.Write(id, []byte(content)); err != nil {
		t.Fatalf("Write(%q): %v", id, err)
	}
}

func TestCleanID(t *testing.T) {
	bad := []string{
		"", "   ", "/etc/passwd", "../secret", "a/../../b", "a//b",
		".hidden", "_files/x", "a\x00b", "a#b", "a?b", "a:b",
		strings.Repeat("x", 130),
	}
	for _, id := range bad {
		if _, err := cleanID(id); err == nil {
			t.Errorf("cleanID(%q) 应返回错误", id)
		}
	}
	good := map[string]string{
		"index":      "index",
		"notes/go":   "notes/go",
		"a b/c":      "a b/c",
		"notes/x.md": "notes/x",
		`notes\win`:  "notes/win",
		"中文/页面":      "中文/页面",
		"a.b/c-d_e":  "a.b/c-d_e",
	}
	for in, want := range good {
		got, err := cleanID(in)
		if err != nil {
			t.Errorf("cleanID(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("cleanID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteReadDeleteLifecycle(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "notes/hello", "# 你好\n\n内容\n")

	b, id, err := s.Read("notes/hello")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if id != "notes/hello" || string(b) != "# 你好\n\n内容\n" {
		t.Fatalf("Read 返回 %q %q", id, b)
	}

	// 原子写不应留下临时文件
	entries, err := os.ReadDir(filepath.Join(s.Root, "notes"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".mw-") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}

	if err := s.Delete("notes/hello"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := s.Read("notes/hello"); !errors.Is(err, ErrNotFound) {
		t.Errorf("删除后 Read = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, "notes")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("空目录应被清理: %v", err)
	}
	if err := s.Delete("notes/hello"); !errors.Is(err, ErrNotFound) {
		t.Errorf("重复删除 = %v, want ErrNotFound", err)
	}
}

func TestPathTraversalRejected(t *testing.T) {
	s := newTestStore(t)
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../secret", "a/../../secret", "/etc/passwd"} {
		if _, _, err := s.Read(id); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Read(%q) = %v, want ErrInvalidPath", id, err)
		}
		if _, err := s.Write(id, []byte("x")); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Write(%q) = %v, want ErrInvalidPath", id, err)
		}
		if err := s.Delete(id); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("Delete(%q) = %v, want ErrInvalidPath", id, err)
		}
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("# secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(root, "direct.md")); err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read("link/secret"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("Read 经由目录符号链接逃逸未被拒绝: %v", err)
	}
	if _, err := s.Write("link/new", []byte("x")); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("Write 经由目录符号链接逃逸未被拒绝: %v", err)
	}
	if _, _, err := s.Read("direct"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("Read 经由文件符号链接逃逸未被拒绝: %v", err)
	}
	// 符号链接不应出现在目录与索引中
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for id := range snap.Pages {
		if strings.Contains(id, "secret") || strings.Contains(id, "direct") {
			t.Errorf("索引中出现符号链接目标: %s", id)
		}
	}
	// 数据目录内部不受影响
	write(t, s, "ok", "# ok")
	if _, err := os.Stat(filepath.Join(root, "ok.md")); err != nil {
		t.Errorf("正常写入失败: %v", err)
	}
}

func TestSnapshotTitlesAndTree(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "index", "# 首页\n")
	write(t, s, "notes/go-tips", "前言\n\n```\n# 不是标题\n```\n\n# Go 技巧\n")
	write(t, s, "notes/deep/page", "没有标题\n")

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := snap.Pages["notes/go-tips"].Title; got != "Go 技巧" {
		t.Errorf("标题 = %q, want Go 技巧", got)
	}
	if got := snap.Pages["notes/deep/page"].Title; got != "page" {
		t.Errorf("无标题页面应回退为文件名, got %q", got)
	}

	tree := snap.Tree("notes/go-tips")
	if len(tree) != 2 { // index + notes 目录
		t.Fatalf("顶层节点数 = %d, want 2", len(tree))
	}
	var notes *TreeNode
	for _, n := range tree {
		if n.IsDir && n.Name == "notes" {
			notes = n
		}
	}
	if notes == nil || !notes.Open {
		t.Fatalf("包含当前页面的目录应展开: %+v", notes)
	}
	var active *TreeNode
	for _, n := range notes.Children {
		if n.Active {
			active = n
		}
	}
	if active == nil || active.ID != "notes/go-tips" {
		t.Errorf("当前页面未标记为 active")
	}
	if len(tree[0].Children) == 0 && tree[0].IsDir {
		t.Errorf("目录节点应包含子节点")
	}
}

func TestAtomicWriteErrorKeepsOldContent(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "page", "# 旧内容\n")
	if _, err := s.Write("page", bytes.Repeat([]byte("x"), maxPageSize+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("超大内容 = %v, want ErrTooLarge", err)
	}
	b, _, err := s.Read("page")
	if err != nil || string(b) != "# 旧内容\n" {
		t.Fatalf("失败写入破坏了旧内容: %q %v", b, err)
	}
}

func TestSearchAndSnippets(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "index", "# 首页\n\n这里介绍 Go 语言。\n")
	write(t, s, "notes/other", "# 其他\n\n正文提到 go 小写。\n")
	write(t, s, "unrelated", "# 无关\n\n没有匹配。\n")

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	hits := snap.Search("go")
	if len(hits) != 2 {
		t.Fatalf("命中数 = %d, want 2", len(hits))
	}
	if hits[0].Title != "首页" && hits[0].Title != "其他" {
		t.Fatalf("意外的结果顺序: %+v", hits)
	}
	var marked bool
	for _, h := range hits {
		for _, p := range h.Parts {
			if p.Match && strings.EqualFold(p.Text, "go") {
				marked = true
			}
		}
	}
	if !marked {
		t.Errorf("结果中缺少高亮片段")
	}
	if got := snap.Search("  "); got != nil {
		t.Errorf("空查询应返回 nil, got %v", got)
	}
}

func TestBacklinks(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "target", "# 目标\n")
	write(t, s, "notes/a", "# A\n\n[[target]] 与 [[Target|别名]]\n")
	write(t, s, "notes/b", "# B\n\n[链接](../target.md) 和 [不存在](../nope.md)\n")
	write(t, s, "notes/c", "# C\n\n[大小写不同](../TARGET.md)\n")
	write(t, s, "self", "# Self\n\n[[self]]\n")

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	links := snap.Backlinks("target")
	if len(links) != 3 {
		t.Fatalf("反向链接数 = %d, want 3 (%v)", len(links), links)
	}
	ids := []string{links[0].ID, links[1].ID, links[2].ID}
	if !(contains(ids, "notes/a") && contains(ids, "notes/b") && contains(ids, "notes/c")) {
		t.Errorf("反向链接来源 = %v", ids)
	}
	if b := snap.Backlinks("self"); len(b) != 0 {
		t.Errorf("自链接不应计入反向链接: %v", b)
	}
	if b := snap.Backlinks("nope"); len(b) != 0 {
		t.Errorf("不存在的目标不应有反向链接: %v", b)
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func TestUploadValidation(t *testing.T) {
	s := newTestStore(t)
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}

	name, err := s.SaveFile("截图 1.PNG", bytes.NewReader(png))
	if err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	if name != "截图 1.png" {
		t.Errorf("文件名 = %q", name)
	}
	if _, _, err := s.File(name); err != nil {
		t.Errorf("File(%q): %v", name, err)
	}

	if _, err := s.SaveFile("evil.html", strings.NewReader("<script>")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("html 上传 = %v, want ErrUnsupported", err)
	}
	if _, err := s.SaveFile("fake.png", strings.NewReader("<script>")); !errors.Is(err, ErrBadFile) {
		t.Errorf("伪装图片 = %v, want ErrBadFile", err)
	}
	if _, err := s.SaveFile("../../../x.png", bytes.NewReader(png)); err != nil {
		t.Errorf("路径式文件名应被清洗而不是越界: %v", err)
	}
	if _, _, err := s.File("../../etc/passwd"); err == nil {
		t.Error("文件读取路径穿越未被拒绝")
	}
	if _, err := s.SaveFile("big.png", bytes.NewReader(make([]byte, maxUpload+1))); !errors.Is(err, ErrTooLarge) {
		t.Errorf("超大文件 = %v, want ErrTooLarge", err)
	}
}

func TestSnapshotIgnoresHiddenAndReservedDirs(t *testing.T) {
	s := newTestStore(t)
	write(t, s, "visible", "# V")
	for _, dir := range []string{".git", "_private", "_files"} {
		full := filepath.Join(s.Root, dir)
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(full, "x.md"), []byte("# hidden"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(s.Root, "UPPER.MD"), []byte("# Upper"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.Pages["visible"]; !ok {
		t.Error("普通页面缺失")
	}
	if _, ok := snap.Pages["UPPER"]; !ok {
		t.Error("大写扩展名页面缺失")
	}
	for id := range snap.Pages {
		if strings.HasPrefix(id, ".") || strings.HasPrefix(id, "_") {
			t.Errorf("隐藏/保留目录混入索引: %s", id)
		}
	}
	if len(snap.Pages) != 2 {
		t.Errorf("页面数 = %d, want 2 (%v)", len(snap.Pages), snap.Pages)
	}
}

func TestNormalizeContent(t *testing.T) {
	cases := map[string]string{
		"a\r\nb":   "a\nb\n",
		"a\rb":     "a\nb\n",
		"a\n":      "a\n",
		"":         "\n",
		"a\n\r\nb": "a\n\nb\n",
	}
	for in, want := range cases {
		if got := normalizeContent(in); got != want {
			t.Errorf("normalizeContent(%q) = %q, want %q", in, got, want)
		}
	}
}
