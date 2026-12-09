package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/coordinator"
	"filesearch/internal/pathmap"
	"filesearch/internal/providers/filesystem"
	"filesearch/internal/providers/sist2"
	"filesearch/internal/providers/unified"
	"filesearch/internal/registry"
)

func TestSettingsHotReloadDirectoriesAndPlugins(t *testing.T) {
	nasRoot := t.TempDir()
	for _, name := range []string{"Documents", "Public", "Photos"} {
		if err := os.MkdirAll(filepath.Join(nasRoot, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dataDir := t.TempDir()
	store, err := cache.Open(filepath.Join(dataDir, "cache.db"), 50)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := &config.Config{
		NASRootDir:    nasRoot,
		DataDir:       dataDir,
		Sist2IndexDir: filepath.Join(dataDir, "sist2"),
		IgnoreNames:   config.DefaultIgnoreNames(),
		Roots:         config.DiscoverAvailableRoots(nasRoot),
	}
	mapper := pathmap.New(cfg.Roots, cfg.IgnoreNames, "192.168.1.100")
	reg := registry.New()

	fsProv := filesystem.New(mapper)
	fsProv.AttachStore(context.Background(), store)
	sistProv := sist2.New("", "", mapper)
	sistProv.AttachManager(cfg, store)
	uniProv := unified.New(fsProv, sistProv)
	uniProv.AttachStore(context.Background(), store)

	reg.RegisterProvider(uniProv)
	reg.RegisterProvider(fsProv)
	reg.RegisterProvider(sistProv)

	coord := coordinator.New(reg, mapper, store, 30)
	srv := New(cfg, mapper, reg, fsProv, coord, store, fstest.MapFS{"index.html": {Data: []byte("ok")}})
	srv.SetSist2Provider(sistProv)

	// 1. GET /api/settings returns all 3 mounted directories and 3 configurable plugins.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var initial struct {
		Directories DirectorySettingsPayload            `json:"directories"`
		Plugins     []registry.PluginSettingsDescriptor `json:"plugins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if len(initial.Directories.Roots) != 3 || len(initial.Plugins) != 3 {
		t.Fatalf("unexpected initial settings: roots=%d plugins=%d", len(initial.Directories.Roots), len(initial.Plugins))
	}

	// 2. Disable Photos and add custom ignore name -> PathMapper hot-reloads immediately.
	dirReq := DirectorySettingsPayload{
		Roots: []DirectoryRootSetting{
			{Name: "Documents", Label: "个人文档", Enabled: true},
			{Name: "Public", Label: "Public", Enabled: true},
			{Name: "Photos", Label: "Photos", Enabled: false},
		},
		IgnoreNames: []string{"@Recycle", "custom_skip"},
	}
	body, _ := json.Marshal(dirReq)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/settings/directories", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings/directories status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(mapper.Roots()) != 2 || mapper.Roots()[0].Label != "个人文档" || !mapper.IsIgnored("custom_skip") {
		t.Fatalf("PathMapper did not hot-reload: roots=%+v ignored=%v", mapper.Roots(), mapper.IgnoreNames())
	}
	if _, _, _, err := mapper.Resolve("/Photos/a.jpg", false); err == nil {
		t.Fatal("disabled root /Photos should be rejected by PathMapper")
	}

	// 3. Persist & verify sist2 schedule + share policy update.
	sist2Payload := map[string]any{
		"job_timeout_sec": 45,
		"content_size_kb": 256,
		"nice_level":      12,
		"schedule": map[string]any{
			"enabled": true,
			"mode":    "weekly",
			"weekday": 0,
			"time":    "03:30",
		},
		"shares": []map[string]any{
			{"share": "Documents", "mode": "full", "exclude_dirs": []string{}},
			{"share": "Public", "mode": "full", "exclude_dirs": []string{"container"}},
			{"share": "Photos", "mode": "fast", "exclude_dirs": []string{}},
		},
	}
	sBody, _ := json.Marshal(sist2Payload)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/api/settings/plugins/sist2", bytes.NewReader(sBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings/plugins/sist2 status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Reload directory settings into a fresh Mapper to confirm SQLite persistence.
	freshMapper := pathmap.New(cfg.Roots, cfg.IgnoreNames, "")
	ApplyPersistedDirectorySettings(context.Background(), cfg, store, freshMapper)
	if len(freshMapper.Roots()) != 2 || !freshMapper.IsIgnored("custom_skip") {
		t.Fatalf("persisted directory settings not restored: %+v", freshMapper.Roots())
	}
}
