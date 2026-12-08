package coordinator

import (
	"context"
	"fmt"
	"sync"
	"time"

	"filesearch/internal/cache"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/query"
	"filesearch/internal/registry"
)

// Coordinator compiles extensible SearchRequests, dispatches to the target SearchProvider,
// runs EnricherPlugins, streams SearchEvents, and records history.
type Coordinator struct {
	reg            *registry.Registry
	mapper         *pathmap.Mapper
	store          *cache.Store
	defaultTimeout time.Duration
}

func New(reg *registry.Registry, mapper *pathmap.Mapper, store *cache.Store, defaultTimeoutSec int) *Coordinator {
	if defaultTimeoutSec <= 0 {
		defaultTimeoutSec = 120
	}
	return &Coordinator{
		reg:            reg,
		mapper:         mapper,
		store:          store,
		defaultTimeout: time.Duration(defaultTimeoutSec) * time.Second,
	}
}

// SyncResult is returned by ExecuteSync for non-streaming HTTP/MCP callers.
type SyncResult struct {
	Provider  string             `json:"provider"`
	Query     string             `json:"query"`
	TotalHits int                `json:"total_hits"`
	Truncated bool               `json:"truncated"`
	ElapsedMS int64              `json:"elapsed_ms"`
	Warnings  []string           `json:"warnings,omitempty"`
	Hits      []plugin.SearchHit `json:"hits"`
}

// Compile validates and normalizes a SearchRequest against the Registry and PathMapper.
func (c *Coordinator) Compile(req plugin.SearchRequest) (plugin.SearchProvider, *plugin.CompiledQuery, error) {
	if req.Provider == "" {
		req.Provider = "filesystem"
	}
	provider, ok := c.reg.Provider(req.Provider)
	if !ok {
		return nil, nil, fmt.Errorf("未知搜索模式: %s", req.Provider)
	}

	roots, err := c.mapper.NormalizeSearchRoots(req.Roots)
	if err != nil {
		return nil, nil, fmt.Errorf("无效目录范围: %w", err)
	}

	expr, err := query.Parse(req.Query, req.Regex, req.CaseSensitive)
	if err != nil {
		return nil, nil, err
	}

	parsedFilters := make(map[string]plugin.ParsedFilter)
	excludeDirs := make(map[string]bool)
	maxDepth := 0

	for filterID, rawVal := range req.Filters {
		if rawVal == nil {
			continue
		}
		fp, exists := c.reg.Filter(filterID)
		if !exists {
			// Ignore unknown filters gracefully so old presets never break.
			continue
		}
		if !registry.FilterAppliesTo(fp, provider.ID()) {
			continue
		}
		val, err := fp.Parse(rawVal)
		if err != nil {
			return nil, nil, fmt.Errorf("筛选条件 %s 无效: %w", fp.Label(), err)
		}
		if val == nil {
			continue
		}
		parsedFilters[filterID] = plugin.ParsedFilter{
			Plugin: fp,
			Value:  val,
		}
		if filterID == "exclude_dirs" {
			if m, ok := val.(map[string]bool); ok {
				for k, v := range m {
					excludeDirs[k] = v
				}
			}
		}
		if filterID == "max_depth" {
			if d, ok := val.(int); ok {
				maxDepth = d
			}
		}
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}

	sortBy := req.SortBy
	if sortBy == "" {
		if provider.ID() == "qumagie" {
			sortBy = "time"
		} else {
			sortBy = "relevance"
		}
	}
	sortOrder := req.SortOrder
	if sortOrder == "" {
		sortOrder = "desc"
	}

	cq := &plugin.CompiledQuery{
		Request:     req,
		Roots:       roots,
		Expr:        expr,
		Filters:     parsedFilters,
		Options:     req.Options,
		SortBy:      sortBy,
		SortOrder:   sortOrder,
		Limit:       limit,
		ExcludeDirs: excludeDirs,
		MaxDepth:    maxDepth,
	}
	return provider, cq, nil
}

// ExecuteStream runs the search and streams enriched SearchEvents to emit.
func (c *Coordinator) ExecuteStream(ctx context.Context, req plugin.SearchRequest, emit plugin.EventEmitter) error {
	start := time.Now()
	provider, cq, err := c.Compile(req)
	if err != nil {
		emit(plugin.SearchEvent{Type: "error", Data: map[string]any{"message": err.Error()}})
		return err
	}

	timeout := c.defaultTimeout
	if req.TimeoutSec > 0 && req.TimeoutSec <= 300 {
		timeout = time.Duration(req.TimeoutSec) * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	enrichers := c.reg.Enrichers()
	var (
		emitMu    sync.Mutex
		totalHits int
		truncated bool
		warnings  []string
	)

	wrappedEmit := func(ev plugin.SearchEvent) {
		emitMu.Lock()
		defer emitMu.Unlock()
		switch ev.Type {
		case "hit":
			if hit, ok := ev.Data.(plugin.SearchHit); ok {
				hit.SMBPath = c.mapper.SMBPath(hit.RelPath)
				for _, en := range enrichers {
					en.Enrich(runCtx, &hit)
				}
				totalHits++
				emit(plugin.SearchEvent{Type: "hit", Data: hit})
			}
		case "stage":
			if m, ok := ev.Data.(map[string]any); ok {
				if t, ok := m["truncated"].(bool); ok && t {
					truncated = true
				}
				if capFlag, ok := m["capped"].(bool); ok && capFlag {
					truncated = true
				}
				if w, ok := m["warning"].(string); ok && w != "" {
					warnings = append(warnings, w)
				}
			}
			emit(ev)
		default:
			emit(ev)
		}
	}

	err = provider.Execute(runCtx, cq, wrappedEmit)
	elapsed := time.Since(start).Milliseconds()

	if err != nil && runCtx.Err() != context.Canceled {
		emit(plugin.SearchEvent{Type: "error", Data: map[string]any{"message": err.Error()}})
	}

	emit(plugin.SearchEvent{
		Type: "done",
		Data: map[string]any{
			"total_hits": totalHits,
			"truncated":  truncated,
			"elapsed_ms": elapsed,
			"warnings":   warnings,
			"cancelled":  ctx.Err() == context.Canceled,
		},
	})

	// Persist search history asynchronously unless cancelled immediately with zero query.
	if c.store != nil && (req.Query != "" || len(req.Filters) > 0) {
		histCtx, histCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer histCancel()
		c.store.RecordHistory(histCtx, req, totalHits, elapsed)
	}
	return err
}

// ExecuteSync runs the search and collects all hits into a single SyncResult JSON response.
func (c *Coordinator) ExecuteSync(ctx context.Context, req plugin.SearchRequest) (*SyncResult, error) {
	res := &SyncResult{
		Provider: req.Provider,
		Query:    req.Query,
		Hits:     make([]plugin.SearchHit, 0),
	}
	var runErr error
	err := c.ExecuteStream(ctx, req, func(ev plugin.SearchEvent) {
		switch ev.Type {
		case "hit":
			if hit, ok := ev.Data.(plugin.SearchHit); ok {
				res.Hits = append(res.Hits, hit)
			}
		case "done":
			if m, ok := ev.Data.(map[string]any); ok {
				if v, ok := m["total_hits"].(int); ok {
					res.TotalHits = v
				}
				if v, ok := m["truncated"].(bool); ok {
					res.Truncated = v
				}
				if v, ok := m["elapsed_ms"].(int64); ok {
					res.ElapsedMS = v
				}
				if w, ok := m["warnings"].([]string); ok {
					res.Warnings = w
				}
			}
		case "error":
			if m, ok := ev.Data.(map[string]any); ok {
				if msg, ok := m["message"].(string); ok {
					runErr = fmt.Errorf("%s", msg)
				}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if runErr != nil && len(res.Hits) == 0 {
		return nil, runErr
	}
	res.TotalHits = len(res.Hits)
	return res, nil
}
