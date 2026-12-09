package filesystem

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"filesearch/internal/config"
	"filesearch/internal/filters"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/query"
)

func TestConcurrentWalkStreamingAndFilters(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel string) {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("hello"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("report_top.pdf")
	mustWrite("a/report_mid.pdf")
	mustWrite("a/b/report_deep.pdf")
	mustWrite("skipdir/report_excluded.pdf")
	mustWrite("a/report_ignored.txt")
	mustWrite("@Recycle/report_trash.pdf")

	mapper := pathmap.New([]config.RootConfig{{Name: "Docs", AbsPath: root}}, []string{"@Recycle"}, "")
	p := New(mapper)

	expr, err := query.Parse("report", false, false)
	if err != nil {
		t.Fatal(err)
	}
	extFilter := &filters.ExtensionsFilter{}
	extVal, _ := extFilter.Parse([]string{"pdf"})

	cq := &plugin.CompiledQuery{
		Roots:       []string{"/Docs"},
		Expr:        expr,
		Filters:     map[string]plugin.ParsedFilter{"extensions": {Plugin: extFilter, Value: extVal}},
		ExcludeDirs: map[string]bool{"skipdir": true},
		MaxDepth:    2,
		SortBy:      "name",
		SortOrder:   "asc",
		Limit:       10,
	}

	var streamed int
	var finalHits []plugin.SearchHit
	if err := p.Execute(context.Background(), cq, func(ev plugin.SearchEvent) {
		switch ev.Type {
		case "hit":
			streamed++
		case "snapshot":
			finalHits = ev.Data.([]plugin.SearchHit)
		}
	}); err != nil {
		t.Fatal(err)
	}

	if streamed != 2 {
		t.Fatalf("expected 2 streamed hits, got %d", streamed)
	}
	if len(finalHits) != 2 || finalHits[0].Name != "report_mid.pdf" || finalHits[1].Name != "report_top.pdf" {
		t.Fatalf("unexpected sorted snapshot hits: %+v", finalHits)
	}
}
