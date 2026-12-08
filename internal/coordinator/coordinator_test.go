package coordinator_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filesearch/internal/api"
	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/coordinator"
	"filesearch/internal/extractors"
	"filesearch/internal/filters"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/doccontent"
	"filesearch/internal/providers/filesystem"
	"filesearch/internal/providers/unified"
	"filesearch/internal/registry"
	"filesearch/internal/webembed"
)

// customPrefixFilter proves adding a brand-new FilterPlugin works with zero core changes.
type customPrefixFilter struct{}

func (f *customPrefixFilter) ID() string    { return "custom_name_prefix" }
func (f *customPrefixFilter) Label() string { return "文件名前缀" }
func (f *customPrefixFilter) Group() string { return "custom" }
func (f *customPrefixFilter) Order() int    { return 999 }
func (f *customPrefixFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StageCandidate}
}
func (f *customPrefixFilter) ApplicableProviders() []string { return []string{"filesystem"} }
func (f *customPrefixFilter) HasDynamicOptions() bool       { return false }
func (f *customPrefixFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *customPrefixFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{Key: f.ID(), Label: f.Label(), Widget: "text"}
}
func (f *customPrefixFilter) Parse(raw any) (any, error) {
	s, _ := raw.(string)
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	return strings.TrimSpace(s), nil
}
func (f *customPrefixFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	prefix, _ := parsed.(string)
	return strings.HasPrefix(item.Name, prefix), nil
}

func TestEndToEndFilenameContentExtensibleFilterAndAPI(t *testing.T) {
	tmp := t.TempDir()
	shareDocs := filepath.Join(tmp, "Documents")
	if err := os.MkdirAll(filepath.Join(shareDocs, "工作文档"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(shareDocs, "@Recycle"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create test files: Markdown, ignored recycle file, and a real .docx ZIP with core.xml year=2024.
	if err := os.WriteFile(filepath.Join(shareDocs, "工作文档", "2025年体检报告.md"), []byte("# 年度体检\n血压正常，建议复查。"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDocs, "@Recycle", "2025年体检报告_删除.md"), []byte("不应被搜到"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMiniDocx(t, filepath.Join(shareDocs, "工作文档", "租房合同.docx"), "2024-06-15T10:00:00Z", "甲方与乙方签订房屋租赁合同，押金两万元。")

	cfg := &config.Config{
		DataDir:           filepath.Join(tmp, "data"),
		SMBHost:           "192.168.1.100",
		CacheMaxMB:        50,
		DocWorkers:        2,
		DefaultTimeoutSec: 30,
		IgnoreNames:       []string{"@Recycle"},
		Roots: []config.RootConfig{
			{Name: "Documents", Label: "Documents", AbsPath: shareDocs},
		},
	}

	store, err := cache.Open(filepath.Join(cfg.DataDir, "cache.db"), cfg.CacheMaxMB)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	mapper := pathmap.New(cfg.Roots, cfg.IgnoreNames, cfg.SMBHost)
	reg := registry.New()
	fsProv := filesystem.New(mapper)
	docProv := doccontent.New(fsProv, reg, store, 2)
	uniProv := unified.New(fsProv)

	extractors.RegisterBuiltins(reg, cfg)
	filters.RegisterBuiltins(reg, nil)
	reg.RegisterFilter(&customPrefixFilter{}) // Dynamic extension test
	reg.RegisterProvider(uniProv)
	reg.RegisterProvider(plugin.WithFilters(fsProv, "custom_name_prefix"))
	reg.RegisterProvider(docProv)

	coord := coordinator.New(reg, mapper, store, 30)
	srv := api.New(cfg, mapper, reg, fsProv, coord, store, webembed.Dist())

	// 1. Verify /api/capabilities exposes the dynamically registered filter.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("capabilities status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "custom_name_prefix") {
		t.Fatal("expected custom filter to appear in /api/capabilities")
	}

	// 2. Verify filename search ignores @Recycle and applies custom plugin filter.
	res, err := coord.ExecuteSync(context.Background(), plugin.SearchRequest{
		Provider: "filesystem",
		Roots:    []string{"/Documents"},
		Query:    "体检",
		Filters:  map[string]any{"custom_name_prefix": "2025年"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalHits != 1 || res.Hits[0].Name != "2025年体检报告.md" {
		t.Fatalf("unexpected filename hits: %+v", res.Hits)
	}

	// Unsupported conditions must be rejected rather than silently ignored.
	if _, _, err := coord.Compile(plugin.SearchRequest{Provider: "filesystem", Filters: map[string]any{"doc_year": map[string]any{"min": 2024}}}); err == nil {
		t.Fatal("unsupported condition silently accepted")
	}
	// 3. Verify doc_content searches inside .docx Chinese 2-char term AND filters by embedded doc_year=2024.
	docRes, err := coord.ExecuteSync(context.Background(), plugin.SearchRequest{
		Provider: "doc_content",
		Roots:    []string{"/Documents/工作文档"},
		Query:    "押金",
		Filters: map[string]any{
			"extensions": []string{"docx"},
			"doc_year":   map[string]any{"min": 2024, "max": 2024},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if docRes.TotalHits != 1 || docRes.Hits[0].Name != "租房合同.docx" {
		t.Fatalf("expected 租房合同.docx, got %+v", docRes.Hits)
	}
	if len(docRes.Hits[0].Snippets) == 0 || !strings.Contains(docRes.Hits[0].Snippets[0].Text, "押金") {
		t.Fatalf("expected snippet containing 押金, got %+v", docRes.Hits[0].Snippets)
	}

	// 4. Verify second doc_content search hits SQLite lazy cache.
	docRes2, err := coord.ExecuteSync(context.Background(), plugin.SearchRequest{
		Provider: "doc_content",
		Roots:    []string{"/Documents/工作文档"},
		Query:    "押金",
	})
	if err != nil || docRes2.TotalHits != 1 {
		t.Fatalf("second doc_content run failed: err=%v hits=%d", err, docRes2.TotalHits)
	}
	if hit, _ := docRes2.Hits[0].Metadata["cache_hit"].(bool); !hit {
		t.Fatalf("expected second run to hit SQLite lazy cache, metadata=%+v", docRes2.Hits[0].Metadata)
	}

	// 5. Verify HTTP preview blocks traversal and serves valid markdown.
	recBad := httptest.NewRecorder()
	srv.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/files/preview?path=/Documents/../../etc/passwd", nil))
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for traversal, got %d", recBad.Code)
	}

	recOK := httptest.NewRecorder()
	srv.ServeHTTP(recOK, httptest.NewRequest(http.MethodGet, "/api/files/preview?format=json&path=/Documents/%E5%B7%A5%E4%BD%9C%E6%96%87%E6%A1%A3/2025%E5%B9%B4%E4%BD%93%E6%A3%80%E6%8A%A5%E5%91%8A.md", nil))
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for preview, got %d (%s)", recOK.Code, recOK.Body.String())
	}
	var prev map[string]any
	if err := json.Unmarshal(recOK.Body.Bytes(), &prev); err != nil || !strings.Contains(prev["content"].(string), "血压正常") {
		t.Fatalf("unexpected preview body: %s", recOK.Body.String())
	}
}

func writeMiniDocx(t *testing.T, dest, createdISO, bodyText string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	add := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	add("docProps/core.xml", `<?xml version="1.0" encoding="UTF-8"?><cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dcterms="http://purl.org/dc/terms/"><dcterms:created>`+createdISO+`</dcterms:created></cp:coreProperties>`)
	add("word/document.xml", `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>`+bodyText+`</w:t></w:r></w:p></w:body></w:document>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
