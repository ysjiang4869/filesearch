package unified

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"filesearch/internal/cache"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
)

// Provider fans out queries concurrently across fast sub-providers (filesystem + qumagie + optional sist2)
// and merges hits by RelPath so one file appears once with combined badges and snippets.
type Provider struct {
	subProviders []plugin.SearchProvider
	store        *cache.Store

	cfgMu      sync.RWMutex
	timeout    time.Duration
	enabledIDs map[string]bool
}

func New(subs ...plugin.SearchProvider) *Provider {
	enabled := make(map[string]bool, len(subs))
	for _, s := range subs {
		enabled[s.ID()] = true
	}
	return &Provider{
		subProviders: subs,
		timeout:      15 * time.Second,
		enabledIDs:   enabled,
	}
}

// AttachStore loads persisted unified plugin settings from SQLite.
func (p *Provider) AttachStore(ctx context.Context, store *cache.Store, initialDisabled ...string) {
	p.store = store
	if len(initialDisabled) > 0 {
		p.cfgMu.Lock()
		for _, id := range initialDisabled {
			p.enabledIDs[id] = false
		}
		p.cfgMu.Unlock()
	}
	if store == nil {
		return
	}
	var saved map[string]any
	if ok, err := store.GetSetting(ctx, "plugin:unified", &saved); err == nil && ok {
		p.applySettings(saved)
	}
}

func (p *Provider) SettingsSchema() []plugin.FieldSchema {
	minT, maxT := 3.0, 60.0
	opts := make([]plugin.OptionItem, 0, len(p.subProviders))
	for _, sp := range p.subProviders {
		opts = append(opts, plugin.OptionItem{Value: sp.ID(), Label: sp.Name()})
	}
	return []plugin.FieldSchema{
		{
			Key:          "timeout_sec",
			Label:        "单来源超时上限（秒）",
			Description:  "综合快搜等待单个子数据源的最长时间；超时会保留已流式返回的命中",
			Widget:       "number",
			DefaultValue: 15,
			Min:          &minT,
			Max:          &maxT,
		},
		{
			Key:         "enabled_sources",
			Label:       "参与综合快搜的数据源",
			Description: "勾选会在综合快搜时并发聚合的来源",
			Widget:      "chips",
			Options:     opts,
		},
	}
}

func (p *Provider) GetSettings() map[string]any {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	enabled := make([]string, 0, len(p.subProviders))
	for _, sp := range p.subProviders {
		if p.enabledIDs[sp.ID()] {
			enabled = append(enabled, sp.ID())
		}
	}
	return map[string]any{
		"timeout_sec":     int(p.timeout.Round(time.Second).Seconds()),
		"enabled_sources": enabled,
	}
}

func (p *Provider) UpdateSettings(ctx context.Context, values map[string]any) error {
	p.applySettings(values)
	if p.store != nil {
		return p.store.SetSetting(ctx, "plugin:unified", p.GetSettings())
	}
	return nil
}

func (p *Provider) applySettings(values map[string]any) {
	p.cfgMu.Lock()
	defer p.cfgMu.Unlock()
	curSec := int(p.timeout.Round(time.Second).Seconds())
	if t := common.OptionInt(values, "timeout_sec", curSec); t >= 3 && t <= 60 {
		p.timeout = time.Duration(t) * time.Second
	}
	if raw, exists := values["enabled_sources"]; exists {
		next := make(map[string]bool, len(p.subProviders))
		switch list := raw.(type) {
		case []string:
			for _, id := range list {
				next[id] = true
			}
		case []any:
			for _, item := range list {
				if id, ok := item.(string); ok {
					next[id] = true
				}
			}
		}
		if len(next) > 0 {
			p.enabledIDs = next
		}
	}
}

func (p *Provider) activeSubProviders() ([]plugin.SearchProvider, time.Duration) {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	out := make([]plugin.SearchProvider, 0, len(p.subProviders))
	for _, sp := range p.subProviders {
		if len(p.enabledIDs) == 0 || p.enabledIDs[sp.ID()] {
			out = append(out, sp)
		}
	}
	if len(out) == 0 {
		out = append(out, p.subProviders...)
	}
	return out, p.timeout
}

func (p *Provider) QueryCapabilities() plugin.QueryCapabilities {
	return plugin.QueryCapabilities{Regex: true, CaseSensitive: true, Hint: "输入关键词快速查找；多个关键词用空格分开"}
}
func (p *Provider) ID() string   { return "unified" }
func (p *Provider) Name() string { return "综合快搜" }
func (p *Provider) Description() string {
	return "聚合快速来源，结果陆续显示并去重；不执行现场 OCR 或建索引"
}
func (p *Provider) Order() int { return 5 }

func (p *Provider) HealthCheck(ctx context.Context) plugin.ProviderHealth {
	anyOK := false
	for _, sp := range p.subProviders {
		if sp.HealthCheck(ctx).Available {
			anyOK = true
			break
		}
	}
	if !anyOK {
		return plugin.ProviderHealth{Available: false, Message: "无可用的底层数据源"}
	}
	return plugin.ProviderHealth{Available: true}
}

func (p *Provider) SupportedFilterIDs() []string {
	return []string{"categories", "extensions", "year", "date_range", "size_range", "exclude_dirs"}
}

func (p *Provider) SupportedSorts() []plugin.SortOption {
	return []plugin.SortOption{
		{Value: "relevance", Label: "相关性"},
		{Value: "time", Label: "时间"},
		{Value: "size", Label: "文件大小"},
		{Value: "name", Label: "文件名"},
	}
}

func (p *Provider) OptionSchema() []plugin.FieldSchema { return nil }

func (p *Provider) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	subs, timeout := p.activeSubProviders()
	var mu sync.Mutex
	merged := make(map[string]*plugin.SearchHit)
	var wg sync.WaitGroup
	warn := func(name, msg string) {
		mu.Lock()
		defer mu.Unlock()
		emit(plugin.SearchEvent{Type: "stage", Data: map[string]any{"warning": name + "：" + msg}})
	}
	for _, sp := range subs {
		wg.Add(1)
		go func(sub plugin.SearchProvider) {
			defer wg.Done()
			run, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			health := sub.HealthCheck(run)
			if !health.Available {
				warn(sub.Name(), health.Message)
				return
			}
			support := plugin.QuerySupport(sub)
			if (cq.Request.Regex && !support.Regex) || (cq.Request.CaseSensitive && !support.CaseSensitive) {
				warn(sub.Name(), "不支持本次查询选项，已跳过")
				return
			}
			child := *cq
			child.Request = cq.Request
			child.Request.Provider = sub.ID()
			child.Options = nil // source-specific options never leak between providers
			for id := range cq.Filters {
				if !plugin.SupportsFilter(sub, id) {
					warn(sub.Name(), fmt.Sprintf("不支持条件 %s，已跳过此来源", id))
					return
				}
			}
			err := sub.Execute(run, &child, func(ev plugin.SearchEvent) {
				mu.Lock()
				defer mu.Unlock()
				if ev.Type != "hit" {
					if ev.Type == "stage" {
						if m, ok := ev.Data.(map[string]any); ok {
							fwd := make(map[string]any)
							if w, ok := m["warning"].(string); ok && w != "" {
								fwd["warning"] = sub.Name() + "：" + w
							}
							if t, ok := m["truncated"].(bool); ok && t {
								fwd["truncated"] = true
							}
							if c, ok := m["capped"].(bool); ok && c {
								fwd["capped"] = true
							}
							if msg, ok := m["message"].(string); ok && msg != "" {
								fwd["message"] = sub.Name() + "：" + msg
							}
							if len(fwd) > 0 {
								emit(plugin.SearchEvent{Type: "stage", Data: fwd})
							}
						}
					}
					return
				}
				hit, ok := ev.Data.(plugin.SearchHit)
				if !ok {
					return
				}
				if existing, ok := merged[hit.RelPath]; ok {
					mergeHits(existing, hit)
					hit = *existing
				} else {
					cp := hit
					merged[hit.RelPath] = &cp
				}
				emit(plugin.SearchEvent{Type: "hit", Data: hit})
			})
			if err != nil && ctx.Err() == nil {
				if errors.Is(err, context.DeadlineExceeded) {
					limitLabel := timeout.String()
					if timeout >= time.Second {
						limitLabel = fmt.Sprintf("%d 秒", int(timeout.Round(time.Second).Seconds()))
					}
					mu.Lock()
					emit(plugin.SearchEvent{Type: "stage", Data: map[string]any{
						"truncated": true,
						"warning":   fmt.Sprintf("%s：检索超过 %s 已提前结束，已保留当前命中的部分结果（建议缩小目录范围）", sub.Name(), limitLabel),
					}})
					mu.Unlock()
				} else {
					warn(sub.Name(), "本次检索未完成："+err.Error())
				}
			}
		}(sp)
	}
	wg.Wait()
	hits := make([]plugin.SearchHit, 0, len(merged))
	for _, h := range merged {
		hits = append(hits, *h)
	}
	common.SortHits(hits, cq.SortBy, cq.SortOrder)
	if len(hits) > cq.Limit {
		hits = hits[:cq.Limit]
		emit(plugin.SearchEvent{Type: "stage", Data: map[string]any{"truncated": true}})
	}
	emit(plugin.SearchEvent{Type: "snapshot", Data: hits})
	return ctx.Err()
}

func mergeHits(dst *plugin.SearchHit, src plugin.SearchHit) {
	if dst.SourceLabels == nil {
		dst.SourceLabels = map[string]string{}
	}
	for key, label := range src.SourceLabels {
		dst.SourceLabels[key] = label
	}
	seenSrc := make(map[string]bool, len(dst.Sources))
	for _, s := range dst.Sources {
		seenSrc[s] = true
	}
	for _, s := range src.Sources {
		if !seenSrc[s] {
			dst.Sources = append(dst.Sources, s)
			seenSrc[s] = true
		}
	}
	if src.Score > dst.Score {
		dst.Score = src.Score + 15 // Bonus for multi-source match
	} else {
		dst.Score += 15
	}
	seenBadge := make(map[string]bool, len(dst.Badges))
	for _, b := range dst.Badges {
		seenBadge[b.Type+":"+b.Label] = true
	}
	for _, b := range src.Badges {
		k := b.Type + ":" + b.Label
		if !seenBadge[k] {
			dst.Badges = append(dst.Badges, b)
			seenBadge[k] = true
		}
	}
	dst.Snippets = append(dst.Snippets, src.Snippets...)
	if dst.Metadata == nil {
		dst.Metadata = make(map[string]any)
	}
	for k, v := range src.Metadata {
		if _, exists := dst.Metadata[k]; !exists {
			dst.Metadata[k] = v
		}
	}
	if src.DisplayTimeLabel == "拍摄日期" && src.DisplayTime != "" {
		dst.DisplayTime = src.DisplayTime
		dst.DisplayTimeLabel = src.DisplayTimeLabel
	}
}
