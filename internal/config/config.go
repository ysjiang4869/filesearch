package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// RootConfig describes one mounted read-only share root.
type RootConfig struct {
	Name    string `json:"name"`
	Label   string `json:"label,omitempty"`
	AbsPath string `json:"abs_path"`
}

// ExternalExtractorConfig describes an external script or HTTP extractor/OCR adapter.
type ExternalExtractorConfig struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`     // "script" | "http"
	Command    string   `json:"command"`  // for kind="script"
	Args       []string `json:"args"`     // for kind="script"
	Endpoint   string   `json:"endpoint"` // for kind="http"
	AuthHeader string   `json:"auth_header,omitempty"`
	Extensions []string `json:"extensions"` // lowercase without dot, e.g. ["ofd", "png"]
	Priority   int      `json:"priority"`
	NeedsOCR   bool     `json:"needs_ocr"`
	TimeoutSec int      `json:"timeout_sec"`
}

// Config holds runtime configuration for FileSearch.
type Config struct {
	Sist2URL           string
	Sist2Bin           string
	Sist2IndexDir      string
	Sist2IndexesFile   string
	Sist2Quick         bool
	ListenAddr         string
	DataDir            string
	NASRootDir         string
	RootsConfigFile    string
	PluginsDir         string
	AuthToken          string
	SMBHost            string
	CacheMaxMB         int64
	DocWorkers         int
	DefaultTimeoutSec  int
	QuMagieSocket      string
	QuMagieUser        string
	QuMagiePassword    string
	QuMagieDB          string
	QuMagieEnabled     bool
	TesseractLang      string
	RapidOCREndpoint   string
	IgnoreNames        []string
	Roots              []RootConfig
	ExternalExtractors []ExternalExtractorConfig
}

var defaultShareOrder = []struct {
	Name  string
	Label string
}{
	{"Documents", "Documents"},
	{"homes", "homes（用户目录）"},
	{"Photos", "Photos（相册库）"},
	{"Library", "Library（资料库）"},
	{"Family", "Family"},
	{"PC", "PC"},
	{"Public", "Public"},
	{"Multimedia", "Multimedia"},
	{"Media", "Media（影音）"},
	{"Download", "Download（下载）"},
}

var defaultIgnoreNames = []string{
	"@Recycle",
	".@__thumb",
	".@__desc",
	".@upload_cache",
	".streams",
	".qsync",
	".qsync_sn",
	".DS_Store",
	".AppleDouble",
	".AppleDB",
	".git",
	"node_modules",
	"TheVolumeSettingsFolder",
	"@Recently-Snapshot",
}

// Load builds Config from environment variables and optional config files.
func Load() (*Config, error) {
	cfg := &Config{
		Sist2URL:          strings.TrimRight(os.Getenv("FILESEARCH_SIST2_URL"), "/"),
		Sist2Bin:          strings.TrimSpace(os.Getenv("FILESEARCH_SIST2_BIN")),
		Sist2IndexDir:     envOr("FILESEARCH_SIST2_INDEX_DIR", "/index"),
		Sist2IndexesFile:  envOr("FILESEARCH_SIST2_INDEXES", "/data/config/sist2-indexes.json"),
		Sist2Quick:        envBool("FILESEARCH_SIST2_QUICK", false),
		ListenAddr:        envOr("FILESEARCH_ADDR", ":8080"),
		DataDir:           envOr("FILESEARCH_DATA_DIR", "/data"),
		NASRootDir:        envOr("FILESEARCH_NAS_ROOT", "/nas"),
		RootsConfigFile:   envOr("FILESEARCH_ROOTS_CONFIG", "/data/config/roots.json"),
		PluginsDir:        envOr("FILESEARCH_PLUGINS_DIR", "/data/plugins/extractors"),
		AuthToken:         strings.TrimSpace(os.Getenv("FILESEARCH_AUTH_TOKEN")),
		SMBHost:           envOr("FILESEARCH_SMB_HOST", "192.168.1.100"),
		CacheMaxMB:        int64(envInt("FILESEARCH_CACHE_MAX_MB", 200)),
		DocWorkers:        envInt("FILESEARCH_DOC_WORKERS", 2),
		DefaultTimeoutSec: envInt("FILESEARCH_TIMEOUT_SEC", 120),
		QuMagieSocket:     envOr("FILESEARCH_QUMAGIE_SOCKET", "/tmp/mariadb10_mmc.sock"),
		QuMagieUser:       envOr("FILESEARCH_QUMAGIE_USER", "root"),
		QuMagiePassword:   envOr("FILESEARCH_QUMAGIE_PASSWORD", "your_mariadb_password"),
		QuMagieDB:         envOr("FILESEARCH_QUMAGIE_DB", "s01"),
		QuMagieEnabled:    envBool("FILESEARCH_QUMAGIE_ENABLED", true),
		TesseractLang:     envOr("FILESEARCH_TESSERACT_LANG", "chi_sim+eng"),
		RapidOCREndpoint:  strings.TrimSpace(os.Getenv("FILESEARCH_RAPIDOCR_URL")),
		IgnoreNames:       append([]string(nil), defaultIgnoreNames...),
	}

	if extra := strings.TrimSpace(os.Getenv("FILESEARCH_IGNORE_NAMES")); extra != "" {
		for _, part := range strings.Split(extra, ",") {
			if s := strings.TrimSpace(part); s != "" {
				cfg.IgnoreNames = append(cfg.IgnoreNames, s)
			}
		}
	}

	if cfg.DocWorkers < 1 {
		cfg.DocWorkers = 1
	}
	if cfg.DocWorkers > 8 {
		cfg.DocWorkers = 8
	}

	roots, err := loadRoots(cfg.RootsConfigFile, cfg.NASRootDir)
	if err != nil {
		return nil, err
	}
	cfg.Roots = roots

	extList := loadExternalExtractors(cfg.PluginsDir, cfg.RapidOCREndpoint)
	cfg.ExternalExtractors = extList

	return cfg, nil
}

func loadRoots(rootsConfigFile, nasRootDir string) ([]RootConfig, error) {
	if rootsConfigFile != "" {
		if data, err := os.ReadFile(rootsConfigFile); err == nil {
			var parsed []RootConfig
			if err := json.Unmarshal(data, &parsed); err != nil {
				return nil, err
			}
			var valid []RootConfig
			for _, r := range parsed {
				r.Name = strings.Trim(strings.TrimSpace(r.Name), "/")
				if r.Name == "" || r.AbsPath == "" {
					continue
				}
				if r.Label == "" {
					r.Label = r.Name
				}
				if info, err := os.Stat(r.AbsPath); err == nil && info.IsDir() {
					valid = append(valid, r)
				}
			}
			if len(valid) > 0 {
				return valid, nil
			}
		}
	}

	return DiscoverAvailableRoots(nasRootDir), nil
}

// DiscoverAvailableRoots scans nasRootDir for all physically mounted directories, keeping preferred share order first.
func DiscoverAvailableRoots(nasRootDir string) []RootConfig {
	seen := make(map[string]bool)
	var roots []RootConfig

	for _, item := range defaultShareOrder {
		p := filepath.Join(nasRootDir, item.Name)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			roots = append(roots, RootConfig{
				Name:    item.Name,
				Label:   item.Label,
				AbsPath: p,
			})
			seen[item.Name] = true
		}
	}

	entries, err := os.ReadDir(nasRootDir)
	if err == nil {
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") || seen[name] {
				continue
			}
			p := filepath.Join(nasRootDir, name)
			if info, err := os.Stat(p); err == nil && info.IsDir() {
				roots = append(roots, RootConfig{
					Name:    name,
					Label:   name,
					AbsPath: p,
				})
				seen[name] = true
			}
		}
	}

	return roots
}

// DefaultIgnoreNames returns a copy of built-in ignored directory/file names.
func DefaultIgnoreNames() []string {
	return append([]string(nil), defaultIgnoreNames...)
}

func loadExternalExtractors(pluginsDir, rapidOCREndpoint string) []ExternalExtractorConfig {
	var list []ExternalExtractorConfig
	if rapidOCREndpoint != "" {
		list = append(list, ExternalExtractorConfig{
			ID:         "ocr_rapidocr_http",
			Name:       "RapidOCR HTTP 服务",
			Kind:       "http",
			Endpoint:   rapidOCREndpoint,
			Extensions: []string{"png", "jpg", "jpeg", "webp", "bmp", "tif", "tiff", "heic", "pdf"},
			Priority:   90, // Higher than built-in Tesseract when configured
			NeedsOCR:   true,
			TimeoutSec: 60,
		})
	}

	if pluginsDir == "" {
		return list
	}
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		return list
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(pluginsDir, e.Name()))
		if err != nil {
			continue
		}
		var item ExternalExtractorConfig
		if err := json.Unmarshal(data, &item); err != nil {
			continue
		}
		if item.ID == "" || (item.Kind != "script" && item.Kind != "http") {
			continue
		}
		if item.TimeoutSec <= 0 {
			item.TimeoutSec = 45
		}
		list = append(list, item)
	}
	return list
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := strings.TrimSpace(strings.ToLower(os.Getenv(key))); v != "" {
		switch v {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return fallback
}
