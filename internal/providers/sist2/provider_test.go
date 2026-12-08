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
