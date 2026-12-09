package api

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/coordinator"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
	"filesearch/internal/providers/filesystem"
	"filesearch/internal/providers/sist2"
	"filesearch/internal/registry"
)

const Version = "1.2.0"

// Server serves REST/SSE APIs and the embedded Vue SPA.
type Server struct {
	cfg           *config.Config
	mapper        *pathmap.Mapper
	reg           *registry.Registry
	fsProvider    *filesystem.Provider
	sist2Provider *sist2.Provider
	coord         *coordinator.Coordinator
	store         *cache.Store
	staticFS      fs.FS
	mux           *http.ServeMux
}

// SetSist2Provider binds the sist2 provider for task status/run/stop management APIs.
func (s *Server) SetSist2Provider(p *sist2.Provider) {
	s.sist2Provider = p
}

func New(
	cfg *config.Config,
	mapper *pathmap.Mapper,
	reg *registry.Registry,
	fsProvider *filesystem.Provider,
	coord *coordinator.Coordinator,
	store *cache.Store,
	staticFS fs.FS,
) *Server {
	s := &Server{
		cfg:        cfg,
		mapper:     mapper,
		reg:        reg,
		fsProvider: fsProvider,
		coord:      coord,
		store:      store,
		staticFS:   staticFS,
		mux:        http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Optional Bearer/Query token auth when FILESEARCH_AUTH_TOKEN is configured.
	if s.cfg.AuthToken != "" && strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/health" {
		if !s.authorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) authorized(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		if strings.TrimSpace(auth[7:]) == s.cfg.AuthToken {
			return true
		}
	}
	if r.URL.Query().Get("token") == s.cfg.AuthToken {
		return true
	}
	if c, err := r.Cookie("filesearch_token"); err == nil && c.Value == s.cfg.AuthToken {
		return true
	}
	return false
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/capabilities", s.handleCapabilities)
	s.mux.HandleFunc("GET /api/filters/{id}/options", s.handleFilterOptions)
	s.mux.HandleFunc("GET /api/roots", s.handleRoots)
	s.mux.HandleFunc("GET /api/tree", s.handleTree)

	s.mux.HandleFunc("POST /api/search/stream", s.handleSearchStream)
	s.mux.HandleFunc("POST /api/search", s.handleSearchSync)

	s.mux.HandleFunc("GET /api/files/preview", s.handleFilePreview)
	s.mux.HandleFunc("GET /api/files/download", s.handleFileDownload)

	s.mux.HandleFunc("GET /api/presets", s.handleListPresets)
	s.mux.HandleFunc("POST /api/presets", s.handleSavePreset)
	s.mux.HandleFunc("DELETE /api/presets/{id}", s.handleDeletePreset)

	s.mux.HandleFunc("GET /api/history", s.handleListHistory)
	s.mux.HandleFunc("DELETE /api/history", s.handleClearHistory)

	s.mux.HandleFunc("GET /api/cache", s.handleCacheStats)
	s.mux.HandleFunc("DELETE /api/cache", s.handleClearCache)

	s.mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	s.mux.HandleFunc("PUT /api/settings/directories", s.handleSaveDirectorySettings)
	s.mux.HandleFunc("PUT /api/settings/plugins/{id}", s.handleSavePluginSettings)

	s.mux.HandleFunc("GET /api/plugins/sist2/status", s.handleSist2Status)
	s.mux.HandleFunc("POST /api/plugins/sist2/run", s.handleSist2Run)
	s.mux.HandleFunc("POST /api/plugins/sist2/stop", s.handleSist2Stop)

	s.mux.HandleFunc("/", s.handleSPA)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	caps := s.reg.Capabilities(r.Context())
	providerHealth := make(map[string]plugin.ProviderHealth, len(caps.Providers))
	for _, p := range caps.Providers {
		providerHealth[p.ID] = p.Health
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"version":   Version,
		"roots":     len(s.mapper.Roots()),
		"providers": providerHealth,
		"extractors": func() map[string]bool {
			m := make(map[string]bool, len(caps.Extractors))
			for _, e := range caps.Extractors {
				m[e.ID] = e.Available
			}
			return m
		}(),
	})
}

func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	caps := s.reg.Capabilities(r.Context())
	writeJSON(w, http.StatusOK, caps)
}

func (s *Server) handleFilterOptions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	fp, ok := s.reg.Filter(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "filter not found"})
		return
	}
	if !fp.HasDynamicOptions() {
		writeJSON(w, http.StatusOK, map[string]any{"options": fp.Schema().Options})
		return
	}
	opts, err := fp.DynamicOptions(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"options": opts})
}

func (s *Server) handleRoots(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"roots":    s.mapper.Roots(),
		"smb_host": s.cfg.SMBHost,
	})
}

func (s *Server) handleTree(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimSpace(r.URL.Query().Get("path"))
	if p == "" || p == "/" {
		roots := s.mapper.Roots()
		nodes := make([]filesystem.TreeNode, 0, len(roots))
		for _, rt := range roots {
			nodes = append(nodes, filesystem.TreeNode{
				Name:        rt.Label,
				LogicalPath: rt.LogicalPath,
				HasChildren: true,
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": "/", "nodes": nodes})
		return
	}
	nodes, err := s.fsProvider.ListSubdirs(p)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "nodes": nodes})
}

func (s *Server) handleSearchStream(w http.ResponseWriter, r *http.Request) {
	var req plugin.SearchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON request: " + err.Error()})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable Nginx buffering for instant SSE
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	_ = s.coord.ExecuteStream(r.Context(), req, func(ev plugin.SearchEvent) {
		payload, err := json.Marshal(ev.Data)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, payload)
		flusher.Flush()
	})
}

func (s *Server) handleSearchSync(w http.ResponseWriter, r *http.Request) {
	var req plugin.SearchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON request: " + err.Error()})
		return
	}
	res, err := s.coord.ExecuteSync(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleFilePreview(w http.ResponseWriter, r *http.Request) {
	logical := strings.TrimSpace(r.URL.Query().Get("path"))
	absPath, _, _, err := s.mapper.Resolve(logical, true)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "不允许访问该路径"})
		return
	}
	fi, err := os.Stat(absPath)
	if err != nil || fi.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件不存在"})
		return
	}

	ext := common.ExtFromName(fi.Name())
	kind := common.PreviewKind(ext)

	// Text/Markdown JSON mode when ?format=json is requested by preview drawer.
	if r.URL.Query().Get("format") == "json" && (kind == "text" || kind == "markdown") {
		f, err := os.Open(absPath)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		defer f.Close()
		const maxPreview = 512 * 1024
		data, _ := io.ReadAll(io.LimitReader(f, maxPreview+1))
		truncated := len(data) > maxPreview
		if truncated {
			data = data[:maxPreview]
		}
		txt := string(data)
		if !utf8.ValidString(txt) {
			txt = strings.ToValidUTF8(txt, " ")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"kind":      kind,
			"name":      fi.Name(),
			"size":      fi.Size(),
			"truncated": truncated,
			"content":   txt,
		})
		return
	}

	// Raw file stream for image/pdf/video inline preview.
	f, err := os.Open(absPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer f.Close()

	ct := mime.TypeByExtension("." + ext)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=300")
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	logical := strings.TrimSpace(r.URL.Query().Get("path"))
	absPath, _, _, err := s.mapper.Resolve(logical, true)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "不允许访问该路径"})
		return
	}
	fi, err := os.Stat(absPath)
	if err != nil || fi.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件不存在"})
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer f.Close()

	encodedName := url.PathEscape(fi.Name())
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", encodedName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (s *Server) handleListPresets(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListPresets(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"presets": items})
}

func (s *Server) handleSavePreset(w http.ResponseWriter, r *http.Request) {
	var p cache.Preset
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "预设名称不能为空"})
		return
	}
	saved, err := s.store.SavePreset(r.Context(), p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeletePreset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeletePreset(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListHistory(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListHistory(r.Context(), 30)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": items})
}

func (s *Server) handleClearHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearHistory(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}

func (s *Server) handleCacheStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.CacheStats(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleClearCache(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearDocCache(r.Context()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "api endpoint not found"})
		return
	}
	cleaned := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if cleaned == "" || cleaned == "." {
		cleaned = "index.html"
	}

	if f, err := s.staticFS.Open(cleaned); err == nil {
		defer f.Close()
		if fi, statErr := f.Stat(); statErr == nil && !fi.IsDir() {
			ext := filepath.Ext(cleaned)
			if ct := mime.TypeByExtension(ext); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			if strings.HasPrefix(cleaned, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			_, _ = io.Copy(w, f)
			return
		}
	}

	// SPA history fallback -> index.html.
	index, err := s.staticFS.Open("index.html")
	if err != nil {
		http.Error(w, "UI assets missing", http.StatusInternalServerError)
		return
	}
	defer index.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.Copy(w, index)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
