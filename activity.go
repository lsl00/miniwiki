package main

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

type wantedPage struct {
	ID      string
	Sources []*Page
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	snap, err := s.store.Snapshot()
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "读取数据失败")
		return
	}
	s.render(w, http.StatusOK, "activity", struct {
		Base
		Recent []*Page
		Wanted []*wantedPage
	}{s.base(w, r, snap, "页面动态", ""), snap.recentPages(), snap.wantedPages()})
}

func (sn *Snapshot) recentPages() []*Page {
	pages := make([]*Page, 0, len(sn.Pages))
	for _, p := range sn.Pages {
		pages = append(pages, p)
	}
	sort.Slice(pages, func(i, j int) bool {
		if pages[i].Mod.Equal(pages[j].Mod) {
			return pages[i].ID < pages[j].ID
		}
		return pages[i].Mod.After(pages[j].Mod)
	})
	return pages[:min(len(pages), 20)]
}

func (sn *Snapshot) wantedPages() []*wantedPage {
	groups := map[string]*wantedPage{}
	for _, p := range sn.Pages {
		seen := map[string]bool{}
		for _, ref := range p.WikiLinks {
			if _, found := sn.resolver.wikiTarget(p.ID, ref); found {
				continue
			}
			id, err := guessedID(p.ID, ref)
			if err != nil {
				continue
			}
			key := strings.ToLower(id)
			group := groups[key]
			if group == nil {
				group = &wantedPage{ID: id}
				groups[key] = group
			} else if id < group.ID {
				group.ID = id
			}
			if !seen[key] {
				group.Sources = append(group.Sources, p)
				seen[key] = true
			}
		}
	}
	wanted := make([]*wantedPage, 0, len(groups))
	for _, group := range groups {
		sort.Slice(group.Sources, func(i, j int) bool { return group.Sources[i].ID < group.Sources[j].ID })
		wanted = append(wanted, group)
	}
	sort.Slice(wanted, func(i, j int) bool {
		if len(wanted[i].Sources) == len(wanted[j].Sources) {
			return wanted[i].ID < wanted[j].ID
		}
		return len(wanted[i].Sources) > len(wanted[j].Sources)
	})
	return wanted
}

type pageHeading struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type pageInfo struct {
	Title    string        `json:"title"`
	Headings []pageHeading `json:"headings,omitempty"`
	Excerpt  string        `json:"excerpt,omitempty"`
}

func (s *Server) handlePageInfo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	snap, err := s.store.Snapshot()
	if err != nil {
		http.Error(w, "读取数据失败", http.StatusInternalServerError)
		return
	}
	ref := q.Get("ref")
	id := q.Get("p")
	if ref != "" {
		id, _ = snap.resolver.wikiTarget(q.Get("from"), ref)
	}
	p := snap.page(id)
	if p == nil {
		http.NotFound(w, r)
		return
	}
	info := describePage(p, ref != "", q.Get("section"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(info)
}

// describePage uses the same heading IDs as the rendered article.
func describePage(p *Page, outline bool, section string) pageInfo {
	ctx := parser.NewContext(parser.WithIDs(newHeadingIDs()))
	doc := refParser.Parse(text.NewReader(p.Text), parser.WithContext(ctx))
	info := pageInfo{Title: p.Title}
	var start, excerpt strings.Builder
	level := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if h, ok := n.(*ast.Heading); ok {
			id, _ := h.AttributeString("id")
			anchor, _ := id.([]byte)
			if outline && len(anchor) > 0 {
				info.Headings = append(info.Headings, pageHeading{string(anchor), nodeText(h, p.Text)})
			}
			if level > 0 && h.Level <= level {
				return ast.WalkStop, nil
			}
			if section != "" && section == string(anchor) {
				level = h.Level
				info.Title = nodeText(h, p.Text)
			}
			return ast.WalkSkipChildren, nil
		}
		if outline {
			return ast.WalkContinue, nil
		}
		var body string
		switch n.Kind() {
		case ast.KindParagraph, ast.KindTextBlock:
			body = nodeText(n, p.Text)
		case ast.KindCodeBlock, ast.KindFencedCodeBlock:
			body = string(n.Lines().Value(p.Text))
		}
		if body != "" {
			if start.Len() < 1200 {
				start.WriteString(body)
				start.WriteByte(' ')
			}
			if level > 0 {
				excerpt.WriteString(body)
				excerpt.WriteByte(' ')
			}
		}
		if excerpt.Len() >= 1200 || (section == "" && start.Len() >= 1200) {
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	if level > 0 {
		info.Excerpt = clip(excerpt.String(), 280)
	} else {
		info.Excerpt = clip(start.String(), 280)
	}
	return info
}
