package unified

import (
	"context"
	"sync"

	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
)

// Provider fans out queries concurrently across fast sub-providers (filesystem + qumagie)
// and merges hits by RelPath so one file appears once with combined badges and snippets.
type Provider struct {
	subProviders []plugin.SearchProvider
}

func New(subs ...plugin.SearchProvider) *Provider {
	return &Provider{subProviders: subs}
}

func (p *Provider) ID() string   { return "unified" }
func (p *Provider) Name() string { return "综合快搜" }
func (p *Provider) Description() string {
	return "同时检索「文件名」与「QuMagie 图片 OCR / AI 标签」，自动按路径去重合并，亚秒级返回"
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
	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{"stage": "unified_start", "message": "正在并发检索文件名与 QuMagie AI/OCR..."},
	})

	var (
		mu      sync.Mutex
		merged  = make(map[string]*plugin.SearchHit)
		order   []string
		wg      sync.WaitGroup
		scanned int64
	)

	for _, sp := range p.subProviders {
		if !sp.HealthCheck(ctx).Available {
			continue
		}
		wg.Add(1)
		go func(sub plugin.SearchProvider) {
			defer wg.Done()
			_ = sub.Execute(ctx, cq, func(ev plugin.SearchEvent) {
				if ev.Type == "stage" {
					if m, ok := ev.Data.(map[string]any); ok {
						if n, ok := m["scanned_files"].(int64); ok {
							mu.Lock()
							scanned += n
							mu.Unlock()
						}
					}
					return
				}
				if ev.Type != "hit" {
					return
				}
				hit, ok := ev.Data.(plugin.SearchHit)
				if !ok {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				if existing, exists := merged[hit.RelPath]; exists {
					mergeHits(existing, hit)
				} else {
					cp := hit
					merged[hit.RelPath] = &cp
					order = append(order, hit.RelPath)
				}
			})
		}(sp)
	}
	wg.Wait()

	hits := make([]plugin.SearchHit, 0, len(order))
	for _, key := range order {
		hits = append(hits, *merged[key])
	}
	common.SortHits(hits, cq.SortBy, cq.SortOrder)
	if len(hits) > cq.Limit {
		hits = hits[:cq.Limit]
	}

	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{
			"stage":         "unified_done",
			"scanned_files": scanned,
			"candidates":    len(hits),
		},
	})
	for _, h := range hits {
		emit(plugin.SearchEvent{Type: "hit", Data: h})
	}
	return ctx.Err()
}

func mergeHits(dst *plugin.SearchHit, src plugin.SearchHit) {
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
