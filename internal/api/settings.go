package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/sist2"
)

const dirSettingsKey = "app:directories"

// DirectoryRootSetting describes one physically mounted share's search visibility & label.
type DirectoryRootSetting struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	LogicalPath string `json:"logical_path"`
	Enabled     bool   `json:"enabled"`
	Mounted     bool   `json:"mounted"`
}

// DirectorySettingsPayload is the persisted & API representation of directory/ignore settings.
type DirectorySettingsPayload struct {
	Roots       []DirectoryRootSetting `json:"roots"`
	IgnoreNames []string               `json:"ignore_names"`
}

// ApplyPersistedDirectorySettings loads saved directory & ignore settings from SQLite at startup
// and applies them to PathMapper (only permitting physically mounted directories under NASRootDir).
func ApplyPersistedDirectorySettings(ctx context.Context, cfg *config.Config, store *cache.Store, mapper *pathmap.Mapper) {
	if store == nil || cfg == nil || mapper == nil {
		return
	}
	var saved DirectorySettingsPayload
	ok, err := store.GetSetting(ctx, dirSettingsKey, &saved)
	if err != nil || !ok {
		return
	}
	activeRoots, ignoreNames := resolveDirectorySettings(cfg, saved)
	mapper.Update(activeRoots, ignoreNames)
}

func resolveDirectorySettings(cfg *config.Config, saved DirectorySettingsPayload) ([]config.RootConfig, []string) {
	available := config.DiscoverAvailableRoots(cfg.NASRootDir)
	availByName := make(map[string]config.RootConfig, len(available))
	for _, r := range available {
		availByName[r.Name] = r
	}

	seen := make(map[string]bool)
	var active []config.RootConfig
	for _, item := range saved.Roots {
		name := strings.Trim(strings.TrimSpace(item.Name), "/")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		rc, mounted := availByName[name]
		if !mounted || !item.Enabled {
			continue
		}
		if lbl := strings.TrimSpace(item.Label); lbl != "" {
			rc.Label = lbl
		}
		active = append(active, rc)
	}

	// Any newly mounted directory not yet recorded in saved settings stays disabled only if user explicitly saved
	// a list, or enabled by default? Enable newly mounted shares by default so mounting a new share "just works".
	for _, rc := range available {
		if !seen[rc.Name] {
			active = append(active, rc)
		}
	}

	ignoreNames := make([]string, 0, len(saved.IgnoreNames))
	ignoreSeen := make(map[string]bool)
	for _, n := range saved.IgnoreNames {
		if s := strings.TrimSpace(n); s != "" && !ignoreSeen[s] {
			ignoreSeen[s] = true
			ignoreNames = append(ignoreNames, s)
		}
	}
	if len(saved.IgnoreNames) == 0 {
		ignoreNames = cfg.IgnoreNames
	}
	return active, ignoreNames
}

func (s *Server) currentDirectorySettings(ctx context.Context) DirectorySettingsPayload {
	available := config.DiscoverAvailableRoots(s.cfg.NASRootDir)
	availByName := make(map[string]config.RootConfig, len(available))
	for _, r := range available {
		availByName[r.Name] = r
	}

	activeMap := make(map[string]pathmap.Root)
	for _, r := range s.mapper.Roots() {
		activeMap[r.Name] = r
	}

	var saved DirectorySettingsPayload
	hasSaved := false
	if s.store != nil {
		if ok, err := s.store.GetSetting(ctx, dirSettingsKey, &saved); err == nil && ok {
			hasSaved = true
		}
	}

	seen := make(map[string]bool)
	out := make([]DirectoryRootSetting, 0, len(available))

	if hasSaved {
		for _, item := range saved.Roots {
			name := strings.Trim(strings.TrimSpace(item.Name), "/")
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			rc, mounted := availByName[name]
			lbl := strings.TrimSpace(item.Label)
			if lbl == "" {
				if mounted {
					lbl = rc.Label
				} else {
					lbl = name
				}
			}
			out = append(out, DirectoryRootSetting{
				Name:        name,
				Label:       lbl,
				LogicalPath: "/" + name,
				Enabled:     item.Enabled && mounted,
				Mounted:     mounted,
			})
		}
	}

	for _, rc := range available {
		if seen[rc.Name] {
			continue
		}
		_, isActive := activeMap[rc.Name]
		lbl := rc.Label
		if ar, ok := activeMap[rc.Name]; ok && ar.Label != "" {
			lbl = ar.Label
		}
		out = append(out, DirectoryRootSetting{
			Name:        rc.Name,
			Label:       lbl,
			LogicalPath: "/" + rc.Name,
			Enabled:     isActive || !hasSaved,
			Mounted:     true,
		})
	}

	return DirectorySettingsPayload{
		Roots:       out,
		IgnoreNames: s.mapper.IgnoreNames(),
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"directories": s.currentDirectorySettings(r.Context()),
		"plugins":     s.reg.PluginSettings(),
	})
}

func (s *Server) handleSaveDirectorySettings(w http.ResponseWriter, r *http.Request) {
	var payload DirectorySettingsPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的 JSON 请求: " + err.Error()})
		return
	}

	available := config.DiscoverAvailableRoots(s.cfg.NASRootDir)
	availByName := make(map[string]config.RootConfig, len(available))
	for _, rc := range available {
		availByName[rc.Name] = rc
	}

	seen := make(map[string]bool)
	cleanedRoots := make([]DirectoryRootSetting, 0, len(payload.Roots))
	activeConfigs := make([]config.RootConfig, 0, len(payload.Roots))
	for _, item := range payload.Roots {
		name := strings.Trim(strings.TrimSpace(item.Name), "/")
		if name == "" || seen[name] {
			continue
		}
		rc, mounted := availByName[name]
		if !mounted {
			continue
		}
		seen[name] = true
		lbl := strings.TrimSpace(item.Label)
		if lbl == "" {
			lbl = rc.Label
		}
		cleanedRoots = append(cleanedRoots, DirectoryRootSetting{
			Name:        name,
			Label:       lbl,
			LogicalPath: "/" + name,
			Enabled:     item.Enabled,
			Mounted:     true,
		})
		if item.Enabled {
			rc.Label = lbl
			activeConfigs = append(activeConfigs, rc)
		}
	}
	if len(activeConfigs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "至少需要启用一个可搜索的共享目录"})
		return
	}

	ignoreSeen := make(map[string]bool)
	cleanedIgnores := make([]string, 0, len(payload.IgnoreNames))
	for _, n := range payload.IgnoreNames {
		if t := strings.TrimSpace(n); t != "" && !ignoreSeen[t] {
			ignoreSeen[t] = true
			cleanedIgnores = append(cleanedIgnores, t)
		}
	}

	toSave := DirectorySettingsPayload{
		Roots:       cleanedRoots,
		IgnoreNames: cleanedIgnores,
	}
	if s.store != nil {
		if err := s.store.SetSetting(r.Context(), dirSettingsKey, toSave); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "保存目录配置失败: " + err.Error()})
			return
		}
	}

	s.mapper.Update(activeConfigs, cleanedIgnores)
	if s.sist2Provider != nil {
		s.sist2Provider.InvalidateCache()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"directories": s.currentDirectorySettings(r.Context()),
		"roots":       s.mapper.Roots(),
	})
}

func (s *Server) handleSavePluginSettings(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	prov, ok := s.reg.Provider(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "插件不存在: " + id})
		return
	}
	cp, ok := prov.(plugin.ConfigurablePlugin)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "该插件未提供可配置项"})
		return
	}
	var values map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&values); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的 JSON 请求: " + err.Error()})
		return
	}
	if err := cp.UpdateSettings(r.Context(), values); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":     prov.ID(),
		"values": cp.GetSettings(),
	})
}

func (s *Server) handleSist2Status(w http.ResponseWriter, r *http.Request) {
	if s.sist2Provider == nil {
		writeJSON(w, http.StatusOK, sist2.StatusSnapshot{
			IndexFiles: []sist2.IndexFileInfo{},
			History:    []cache.TaskRun{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.sist2Provider.Status(r.Context()))
}

func (s *Server) handleSist2Run(w http.ResponseWriter, r *http.Request) {
	if s.sist2Provider == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "sist2 插件未注册"})
		return
	}
	var body struct {
		Shares []string `json:"shares"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body)
	if err := s.sist2Provider.TriggerJob("manual", body.Shares); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status": "started",
		"state":  s.sist2Provider.Status(r.Context()),
	})
}

func (s *Server) handleSist2Stop(w http.ResponseWriter, r *http.Request) {
	if s.sist2Provider == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "sist2 插件未注册"})
		return
	}
	stopped := s.sist2Provider.StopJob()
	writeJSON(w, http.StatusOK, map[string]any{
		"stopped": stopped,
		"state":   s.sist2Provider.Status(r.Context()),
	})
}
