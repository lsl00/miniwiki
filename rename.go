package main

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

var (
	wikiRe       = regexp.MustCompile(`\[\[([^\[\]\r\n]+)\]\]`)
	inlineLinkRe = regexp.MustCompile(`(!?)\[[^\]\n]*\]\(\s*(<[^>\n]*>|[^\s()]+)(?:\s+(?:"[^"\n]*"|'[^'\n]*'|\([^)\n]*\)))?\s*\)`)
	refDefRe     = regexp.MustCompile(`(?m)^[ \t]{0,3}\[[^\]\n]+\]:[ \t]*(<[^>\n]*>|[^\s]+)`)
)

// rewriteAllLinks 在页面移动后更新全站链接。
// oldID 为原页面 ID，newID 为新页面 ID；被移动页面自身的相对链接会被重新计算。
func rewriteAllLinks(st *Store, snap *Snapshot, oldID, newID string) error {
	lr := newLinkResolver(snap.Pages, "")
	var firstErr error
	for _, p := range snap.Pages {
		newSource, destID := p.ID, p.ID
		if p.ID == oldID {
			newSource, destID = newID, newID
		}
		updated, changed := rewriteLinks(p.Text, p.ID, newSource, oldID, newID, lr)
		if !changed {
			continue
		}
		if _, err := st.Write(destID, updated); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("更新 %s 的链接: %w", destID, err)
		}
	}
	return firstErr
}

type srcEdit struct {
	start, end int
	text       string
}

// rewriteLinks 改写一段 Markdown 中的链接，返回新内容与是否发生变化。
// oldSource/newSource 用于解析与生成相对路径；oldTarget/newTarget 是被移动的页面。
func rewriteLinks(src []byte, oldSource, newSource, oldTarget, newTarget string, lr *LinkResolver) ([]byte, bool) {
	protected := protectedRanges(src)
	var edits []srcEdit

	// [[WikiLink]]
	for _, m := range wikiRe.FindAllSubmatchIndex(src, -1) {
		if isProtected(protected, m[0]) {
			continue
		}
		raw := string(src[m[2]:m[3]])
		cut := strings.IndexAny(raw, "|#")
		if cut < 0 {
			cut = len(raw)
		}
		ref := strings.TrimSpace(raw[:cut])
		if ref == "" {
			continue
		}
		id, ok := lr.wikiTarget(oldSource, ref)
		if !ok || id != oldTarget {
			continue
		}
		edits = append(edits, srcEdit{m[2], m[2] + cut, newTarget})
	}

	// [文字](目标) 与 [ref]: 目标
	for _, m := range inlineLinkRe.FindAllSubmatchIndex(src, -1) {
		if isProtected(protected, m[0]) || string(src[m[2]:m[3]]) == "!" {
			continue
		}
		if e, ok := rewriteDest(src[m[4]:m[5]], oldSource, newSource, oldTarget, newTarget, lr); ok {
			e.start, e.end = m[4], m[5]
			edits = append(edits, e)
		}
	}
	for _, m := range refDefRe.FindAllSubmatchIndex(src, -1) {
		if isProtected(protected, m[0]) {
			continue
		}
		if e, ok := rewriteDest(src[m[2]:m[3]], oldSource, newSource, oldTarget, newTarget, lr); ok {
			e.start, e.end = m[2], m[3]
			edits = append(edits, e)
		}
	}

	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var out bytes.Buffer
	last, changed := 0, false
	for _, e := range edits {
		if e.start < last || e.start >= e.end {
			continue
		}
		out.Write(src[last:e.start])
		out.WriteString(e.text)
		last = e.end
		changed = true
	}
	if !changed {
		return src, false
	}
	out.Write(src[last:])
	return out.Bytes(), true
}

func rewriteDest(dst []byte, oldSource, newSource, oldTarget, newTarget string, lr *LinkResolver) (srcEdit, bool) {
	raw := string(dst)
	angle := len(raw) >= 2 && raw[0] == '<' && raw[len(raw)-1] == '>'
	dest := raw
	if angle {
		dest = raw[1 : len(raw)-1]
	}
	id, frag, ok := docRef(oldSource, dest)
	if !ok {
		return srcEdit{}, false
	}
	target, found := lr.lookup(id)
	if !found {
		return srcEdit{}, false
	}
	isRoute := strings.HasPrefix(dest, "/view/") || strings.HasPrefix(dest, "/edit/")
	changed := false
	if target == oldTarget {
		target, changed = newTarget, true
	}
	// 页面没被移动，且链接目标也不是被改名的页面 → 无需改动
	if !changed && (isRoute || oldSource == newSource) {
		return srcEdit{}, false
	}

	var out string
	if isRoute {
		if strings.HasPrefix(dest, "/edit/") {
			out = editHref(target)
		} else {
			out = pageHref(target, "")
		}
	} else {
		out = escapePath(relPathFrom(newSource, target) + mdExt)
	}
	if frag != "" {
		out += "#" + url.PathEscape(frag)
	}
	if angle {
		out = "<" + out + ">"
	}
	return srcEdit{text: out}, true
}

// relPathFrom 计算从 fromID 所在目录到 targetID 的相对路径（不含 .md）。
func relPathFrom(fromID, targetID string) string {
	var from []string
	if dir := path.Dir(fromID); dir != "." && dir != "/" {
		from = strings.Split(dir, "/")
	}
	to := strings.Split(targetID, "/")
	i := 0
	for i < len(from) && i < len(to)-1 && from[i] == to[i] {
		i++
	}
	out := make([]string, 0, len(from)-i+len(to)-i)
	for j := i; j < len(from); j++ {
		out = append(out, "..")
	}
	out = append(out, to[i:]...)
	return strings.Join(out, "/")
}

func escapePath(p string) string {
	return (&url.URL{Path: p}).String()
}

// protectedRanges 返回不应改写的源码区间：代码块、行内代码与原始 HTML。
func protectedRanges(src []byte) [][2]int {
	doc := refParser.Parse(text.NewReader(src))
	var out [][2]int
	add := func(s text.Segment) {
		if s.Stop > s.Start {
			out = append(out, [2]int{s.Start, s.Stop})
		}
	}
	addLines := func(segs *text.Segments) {
		if segs == nil {
			return
		}
		for i := 0; i < segs.Len(); i++ {
			add(segs.At(i))
		}
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.FencedCodeBlock:
			addLines(v.Lines())
		case *ast.CodeBlock:
			addLines(v.Lines())
		case *ast.HTMLBlock:
			addLines(v.Lines())
		case *ast.RawHTML:
			addLines(v.Segments)
		case *ast.CodeSpan:
			for c := v.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					add(t.Segment)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

func isProtected(ranges [][2]int, pos int) bool {
	for _, r := range ranges {
		if r[0] > pos {
			return false
		}
		if pos < r[1] {
			return true
		}
	}
	return false
}
