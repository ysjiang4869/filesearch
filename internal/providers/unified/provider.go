package unified

import (
	"context"
	"fmt"
	"sync"
	"time"

	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
)

// Provider fans out queries concurrently across fast sub-providers (filesystem + qumagie)
// and merges hits by RelPath so one file appears once with combined badges and snippets.
type Provider struct {
	subProviders []plugin.SearchProvider
	timeout      time.Duration
}

func New(subs ...plugin.SearchProvider) *Provider {
	return &Provider{subProviders: subs, timeout: 3 * time.Second}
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
	var mu sync.Mutex
	merged := make(map[string]*plugin.SearchHit)
	var wg sync.WaitGroup
	warn := func(name, msg string) {
		mu.Lock()
		defer mu.Unlock()
		emit(plugin.SearchEvent{Type: "stage", Data: map[string]any{"warning": name + "：" + msg}})
	}
	for _, sp := range p.subProviders {
		wg.Add(1)
		go func(sub plugin.SearchProvider) {
			defer wg.Done()
			run, cancel := context.WithTimeout(ctx, p.timeout)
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
						emit(ev)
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
				warn(sub.Name(), "本次检索未完成："+err.Error())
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
