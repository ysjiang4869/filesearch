package sist2

import (
	"context"
	"encoding/json"
	"filesearch/internal/config"
	"filesearch/internal/filters"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/query"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A matching document after an entire rejected page must still be returned.
func TestPaginationFilteringAndScope(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "answer.pdf"), []byte("test"), 0600)
	mapper := pathmap.New([]config.RootConfig{{Name: "Docs", AbsPath: root}}, nil, "")
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/i" {
			fmt.Fprintf(w, `{"searchBackend":"sqlite","indices":[{"id":7,"name":"test","root":%q}]}`, root)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		pages++
		rows := make([]map[string]any, 0)
		if _, ok := req["after"]; !ok {
			for i := 0; i < 100; i++ {
				rows = append(rows, map[string]any{"_source": map[string]any{"name": fmt.Sprint(i), "extension": "txt"}, "sort": []string{"1", fmt.Sprint(i)}})
			}
		} else {
			rows = append(rows, map[string]any{"_source": map[string]any{"name": "answer", "extension": "pdf"}, "sort": []string{"2", "100"}, "highlight": map[string]any{"content": "test <mark>contract</mark>"}})
		}
		json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": rows}})
	}))
	defer server.Close()
	p := New(server.URL, "", mapper)
	expr, _ := query.Parse("contract", false, false)
	f := &filters.ExtensionsFilter{}
	val, err := f.Parse([]string{"pdf"})
	if err != nil {
		t.Fatal(err)
	}
	cq := &plugin.CompiledQuery{Roots: []string{"/Docs"}, Expr: expr, Filters: map[string]plugin.ParsedFilter{"extensions": {Plugin: f, Value: val}}, Limit: 1, SortBy: "relevance", SortOrder: "desc"}
	var hits []plugin.SearchHit
	if err := p.Execute(context.Background(), cq, func(ev plugin.SearchEvent) {
		if ev.Type == "hit" {
			hits = append(hits, ev.Data.(plugin.SearchHit))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if pages != 2 || len(hits) != 1 || hits[0].RelPath != "/Docs/answer.pdf" {
		t.Fatalf("pages=%d hits=%+v", pages, hits)
	}
	if strings.Contains(hits[0].Snippets[0].Text, "<mark>") {
		t.Fatal("markup leaked")
	}
	var unsafe rawHit
	unsafe.Source.Name = "../escape"
	_, ok, _ := p.convert(context.Background(), Index{LogicalRoot: "/Docs"}, []string{"/Docs"}, cq, unsafe)
	if ok {
		t.Fatal("path traversal accepted")
	}
}
func TestBooleanTranslation(t *testing.T) {
	expr, _ := query.Parse(`合同 2025 | "rental contract" -草稿`, false, false)
	q, err := ftsQuery(expr)
	if err != nil || !strings.Contains(q, `"合同" AND "2025"`) || !strings.Contains(q, `NOT "草稿"`) {
		t.Fatalf("q=%s err=%v", q, err)
	}
	expr, _ = query.Parse(`-草稿`, false, false)
	if _, err := ftsQuery(expr); err == nil {
		t.Fatal("negative-only query must be explicit")
	}
}

func TestHighlightPreservesLiteralAngleBrackets(t *testing.T) {
	expr, _ := query.Parse("contract", false, false)
	clean, spans := extractSist2Highlight("if a &lt; b && c &gt; d then <div class=\"x\"> <mark>contract</mark> ok", expr)
	if !strings.Contains(clean, "a < b && c > d") || !strings.Contains(clean, `<div class="x">`) {
		t.Fatalf("literal text lost: %q", clean)
	}
	if strings.Contains(clean, "<mark>") || strings.Contains(clean, "</mark>") {
		t.Fatalf("mark tags leaked: %q", clean)
	}
	if len(spans) != 1 {
		t.Fatalf("expected 1 highlight span, got %+v", spans)
	}
	runes := []rune(clean)
	if got := string(runes[spans[0][0]:spans[0][1]]); got != "contract" {
		t.Fatalf("highlight slice=%q, want contract", got)
	}
}

func TestYearPushdownScoreNormalizationAndDynamicOptions(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "high.pdf"), []byte("a"), 0600)
	os.WriteFile(filepath.Join(root, "low.pdf"), []byte("b"), 0600)
	mapper := pathmap.New([]config.RootConfig{{Name: "Docs", AbsPath: root}}, nil, "")

	var lastReq map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/i" {
			fmt.Fprintf(w, `{"searchBackend":"sqlite","indices":[{"id":42,"name":"文档索引","root":%q}]}`, root)
			return
		}
		lastReq = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&lastReq)
		rows := []map[string]any{
			{"_source": map[string]any{"name": "high", "extension": "pdf", "mtime": 1750000000}, "sort": []string{"-12.5", "1"}},
			{"_source": map[string]any{"name": "low", "extension": "pdf", "mtime": 1750000000}, "sort": []string{"-1.2", "2"}},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"hits": map[string]any{"hits": rows}})
	}))
	defer server.Close()

	p := New(server.URL, "", mapper)
	if h := p.HealthCheck(context.Background()); !h.Available {
		t.Fatalf("health failed: %+v", h)
	}
	// Auto-mapped index should appear in OptionSchema without duplicate "all" item.
	schema := p.OptionSchema()
	if len(schema) != 1 || len(schema[0].Options) != 1 || schema[0].Options[0].Value != "42" {
		t.Fatalf("unexpected option schema: %+v", schema)
	}

	yf := &filters.YearFilter{}
	yval, _ := yf.Parse([]int{2025})
	expr, _ := query.Parse("contract", false, false)
	cq := &plugin.CompiledQuery{
		Roots:     []string{"/Docs"},
		Expr:      expr,
		Filters:   map[string]plugin.ParsedFilter{"year": {Plugin: yf, Value: yval}},
		Limit:     10,
		SortBy:    "relevance",
		SortOrder: "desc",
	}
	var hits []plugin.SearchHit
	if err := p.Execute(context.Background(), cq, func(ev plugin.SearchEvent) {
		if ev.Type == "hit" {
			hits = append(hits, ev.Data.(plugin.SearchHit))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if lastReq["dateMin"] == nil || lastReq["dateMax"] == nil {
		t.Fatalf("expected year pushdown into dateMin/dateMax, got %+v", lastReq)
	}
	if len(hits) != 2 || hits[0].Name != "high.pdf" || hits[0].Score <= hits[1].Score || hits[0].Score < 55 || hits[0].Score >= 95 {
		t.Fatalf("unexpected normalized scores: %+v", hits)
	}
}
