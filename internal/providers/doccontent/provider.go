package doccontent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filesearch/internal/cache"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
	"filesearch/internal/providers/filesystem"
	"filesearch/internal/registry"
)

// Provider implements two-stage funnel full-text document search with optional on-demand OCR
// and SQLite WAL lazy caching.
type Provider struct {
	fsProvider *filesystem.Provider
	reg        *registry.Registry
	store      *cache.Store

	mu                   sync.RWMutex
	workers              int
	defaultMaxCandidates int
}

func New(fsProvider *filesystem.Provider, reg *registry.Registry, store *cache.Store, workers int) *Provider {
	if workers < 1 {
		workers = 2
	}
	p := &Provider{
		fsProvider:           fsProvider,
		reg:                  reg,
		store:                store,
		workers:              workers,
		defaultMaxCandidates: 2000,
	}
	if store != nil {
		var saved map[string]any
		if ok, err := store.GetSetting(context.Background(), "plugin:doc_content", &saved); err == nil && ok {
			p.applySettings(saved)
		}
	}
	return p
}

func (p *Provider) SettingsSchema() []plugin.FieldSchema {
	minW, maxW := 1.0, 8.0
	minC, maxC := 50.0, 10000.0
	return []plugin.FieldSchema{
		{
			Key:          "workers",
			Label:        "文档解析 / OCR 并发数",
			Description:  "按需解析 PDF/Office 或触发 Tesseract OCR 的并发 worker 数（N5105 建议 1～2）",
			Widget:       "number",
			DefaultValue: 2,
			Min:          &minW,
			Max:          &maxW,
		},
		{
			Key:          "default_max_candidates",
			Label:        "默认候选文件上限",
			Description:  "单次按需正文检索的默认候选截断值（防止误扫大目录耗时过久）",
			Widget:       "number",
			DefaultValue: 2000,
			Min:          &minC,
			Max:          &maxC,
		},
	}
}

func (p *Provider) GetSettings() map[string]any {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return map[string]any{
		"workers":                p.workers,
		"default_max_candidates": p.defaultMaxCandidates,
	}
}

func (p *Provider) UpdateSettings(ctx context.Context, values map[string]any) error {
	p.applySettings(values)
	if p.store != nil {
		return p.store.SetSetting(ctx, "plugin:doc_content", p.GetSettings())
	}
	return nil
}

func (p *Provider) applySettings(values map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if w := common.OptionInt(values, "workers", p.workers); w >= 1 && w <= 8 {
		p.workers = w
	}
	if mc := common.OptionInt(values, "default_max_candidates", p.defaultMaxCandidates); mc >= 50 && mc <= 10000 {
		p.defaultMaxCandidates = mc
	}
}

func (p *Provider) ID() string   { return "doc_content" }
func (p *Provider) Name() string { return "文档正文 / 按需 OCR" }
func (p *Provider) Description() string {
	return "两阶段漏斗精准全文检索（md/pdf/docx/xlsx/pptx/doc），支持中文短词匹配；现场解析正文，可选按需 OCR，耗时取决于文件范围"
}
func (p *Provider) Order() int { return 20 }

func (p *Provider) HealthCheck(ctx context.Context) plugin.ProviderHealth {
	return p.fsProvider.HealthCheck(ctx)
}

func (p *Provider) SupportedFilterIDs() []string {
	return []string{"categories", "extensions", "year", "date_range", "size_range", "exclude_dirs", "max_depth", "doc_year"}
}

func (p *Provider) SupportedSorts() []plugin.SortOption {
	return []plugin.SortOption{
		{Value: "relevance", Label: "相关性"},
		{Value: "time", Label: "修改时间"},
		{Value: "size", Label: "文件大小"},
		{Value: "name", Label: "文件名"},
	}
}

func (p *Provider) OptionSchema() []plugin.FieldSchema {
	minCand := 50.0
	maxCand := 10000.0
	minPages := 1.0
	maxPages := 200.0
	return []plugin.FieldSchema{
		{
			Key:          "enable_ocr",
			Label:        "开启按需 OCR（扫描 PDF / 图片）",
			Description:  "仅对无文本层的扫描 PDF 或图片调用 OCR，结果自动写入本地懒缓存，二次搜索秒出",
			Widget:       "toggle",
			DefaultValue: false,
		},
		{
			Key:          "ocr_max_pages",
			Label:        "单 PDF 最大 OCR 页数",
			Description:  "防止超大扫描件耗时过久",
			Widget:       "number",
			DefaultValue: 30,
			Min:          &minPages,
			Max:          &maxPages,
		},
		{
			Key:          "max_candidates",
			Label:        "候选文件上限",
			Description:  "漏斗初筛后最多精查的文件数（防止误选全盘卡顿）",
			Widget:       "number",
			DefaultValue: 2000,
			Min:          &minCand,
			Max:          &maxCand,
		},
	}
}

func (p *Provider) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	p.mu.RLock()
	defaultMaxCand := p.defaultMaxCandidates
	workerCfg := p.workers
	p.mu.RUnlock()

	enableOCR := common.OptionBool(cq.Options, "enable_ocr", false)
	ocrMaxPages := common.OptionInt(cq.Options, "ocr_max_pages", 30)
	maxCandidates := common.OptionInt(cq.Options, "max_candidates", defaultMaxCand)
	if maxCandidates <= 0 {
		maxCandidates = defaultMaxCand
	}
	if enableOCR && maxCandidates > 500 {
		// Keep OCR guard tighter unless user explicitly lowered/scoped.
		if _, explicit := cq.Options["max_candidates"]; !explicit {
			maxCandidates = 200
		}
	}

	extOpts := plugin.ExtractOptions{
		EnableOCR:   enableOCR,
		OCRMaxPages: ocrMaxPages,
		NeedDocYear: cq.Filters["doc_year"].Plugin != nil,
	}

	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{"stage": "funnel_start", "message": "阶段一：正在按目录与文件属性初筛候选文件..."},
	})

	// Stage 1: Funnel candidate discovery (only files supported by at least one registered extractor).
	var (
		candidates []*plugin.Candidate
		capped     bool
	)
	scanned, err := p.fsProvider.ScanCandidatesWithOptions(ctx, cq, filesystem.ScanOptions{
		PreStatFilter: func(_ string, ext string) bool {
			return len(p.reg.ExtractorsFor(ext, extOpts)) > 0
		},
		OnProgress: func(sc int64) {
			emit(plugin.SearchEvent{
				Type: "stage",
				Data: map[string]any{
					"stage":   "funnel_start",
					"message": fmt.Sprintf("阶段一：正在并发初筛候选文件... 已扫描 %d 个文件", sc),
				},
			})
		},
	}, func(c *plugin.Candidate) bool {
		if len(candidates) >= maxCandidates {
			capped = true
			return false
		}
		candidates = append(candidates, c)
		return true
	})
	if err != nil {
		return err
	}

	stagePayload := map[string]any{
		"stage":         "funnel_done",
		"scanned_files": scanned,
		"candidates":    len(candidates),
		"capped":        capped,
	}
	if capped {
		stagePayload["warning"] = fmt.Sprintf("初筛候选文件达到上限 %d 个，已截断；建议缩小目录/后缀/年份或调高候选上限", maxCandidates)
	}
	emit(plugin.SearchEvent{Type: "stage", Data: stagePayload})

	if len(candidates) == 0 {
		return nil
	}

	// Stage 2: Concurrent extraction + lazy SQLite cache + AST query matching.
	var (
		processed atomic.Int64
		cacheHits atomic.Int64
		ocrRuns   atomic.Int64
		hitCount  atomic.Int64
		lastProg  atomic.Int64
		total     = int64(len(candidates))
		jobs      = make(chan *plugin.Candidate, len(candidates))
		wg        sync.WaitGroup
	)
	for _, c := range candidates {
		jobs <- c
	}
	close(jobs)

	workerCount := workerCfg
	if len(candidates) < workerCount {
		workerCount = len(candidates)
	}

	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for cand := range jobs {
				if ctx.Err() != nil {
					return
				}
				if int(hitCount.Load()) >= cq.Limit {
					return
				}

				doc, fromCache, didOCR := p.extractWithCache(ctx, cand, extOpts)
				if fromCache {
					cacheHits.Add(1)
				}
				if didOCR {
					ocrRuns.Add(1)
				}

				doneN := processed.Add(1)
				nowMS := time.Now().UnixMilli()
				prev := lastProg.Load()
				if doneN == total || doneN%5 == 0 || nowMS-prev >= 250 {
					if lastProg.CompareAndSwap(prev, nowMS) || doneN == total {
						emit(plugin.SearchEvent{
							Type: "progress",
							Data: map[string]any{
								"processed":    doneN,
								"total":        total,
								"current_file": cand.RelPath,
								"cache_hits":   cacheHits.Load(),
								"ocr_runs":     ocrRuns.Load(),
							},
						})
					}
				}

				if doc == nil {
					continue
				}
				cand.Extracted = doc

				// Evaluate post-extract filters (e.g., doc_year).
				ok, fErr := common.MatchStage(ctx, cq, plugin.StagePostExtract, cand)
				if fErr != nil || !ok {
					continue
				}

				// Match query against extracted text (or filename as secondary fallback).
				hasQuery := cq.Expr != nil && !cq.Expr.Empty()
				textMatched := !hasQuery || cq.Expr.Match(doc.Text)
				nameMatched := hasQuery && cq.Expr.Match(cand.Name)
				if !textMatched && !nameMatched {
					continue
				}

				source := "content"
				if doc.ExtractKind == "ocr" {
					source = "ondemand_ocr"
				}
				hit := common.HitFromCandidate(cand, source)
				if nameMatched && !textMatched {
					hit.Sources = []string{"filename"}
					hit.Score = 30
				} else {
					hit.Score = 70
					if nameMatched {
						hit.Sources = append(hit.Sources, "filename")
						hit.Score = 95
					}
				}

				if doc.ExtractKind == "ocr" {
					hit.Badges = append(hit.Badges, plugin.Badge{Type: "ocr", Label: "按需 OCR"})
				}
				if doc.DocYear != nil {
					hit.Badges = append(hit.Badges, plugin.Badge{Type: "year", Label: fmt.Sprintf("文档 %d", *doc.DocYear)})
					hit.Metadata["doc_year"] = *doc.DocYear
				}
				if doc.PageCount > 1 {
					hit.Metadata["page_count"] = doc.PageCount
				}
				hit.Metadata["extractor"] = doc.Engine
				hit.Metadata["cache_hit"] = fromCache

				if hasQuery && textMatched {
					hit.Snippets = cq.Expr.ExtractSnippets(doc.Text, source, 3)
				}

				if int(hitCount.Add(1)) <= cq.Limit {
					emit(plugin.SearchEvent{Type: "hit", Data: hit})
				}
			}
		}()
	}
	wg.Wait()

	return ctx.Err()
}

func (p *Provider) extractWithCache(ctx context.Context, cand *plugin.Candidate, opts plugin.ExtractOptions) (doc *plugin.ExtractedDoc, fromCache bool, didOCR bool) {
	exts := p.reg.ExtractorsFor(cand.Ext, opts)
	if len(exts) == 0 {
		return nil, false, false
	}

	// Pass 1: non-OCR extractors (fast text extraction).
	var ocrCandidates []plugin.ExtractorPlugin
	for _, ex := range exts {
		if ex.NeedsOCR() {
			ocrCandidates = append(ocrCandidates, ex)
			continue
		}
		if cached, ok := p.store.GetDoc(ctx, cand.RelPath, cand.Size, cand.MtimeNS, "text", ex.ID()); ok {
			if strings.TrimSpace(cached.Text) != "" || !opts.EnableOCR {
				return cached, true, false
			}
			// Text layer empty & OCR enabled -> fall through to OCR.
			break
		}
		extracted, err := ex.Extract(ctx, cand.AbsPath, opts)
		if err != nil {
			continue
		}
		// Avoid polluting cache with huge plain-text files that are fast to read directly.
		if ex.ID() != "plain_text" {
			_ = p.store.PutDoc(ctx, cand.RelPath, cand.Size, cand.MtimeNS, extracted)
		}
		if strings.TrimSpace(extracted.Text) != "" || !opts.EnableOCR {
			return extracted, false, false
		}
		// Empty text layer (likely scanned PDF) -> fall through to OCR.
		break
	}

	// Pass 2: On-demand OCR fallback (only if EnableOCR is true).
	if !opts.EnableOCR || len(ocrCandidates) == 0 {
		return nil, false, false
	}
	for _, ex := range ocrCandidates {
		if cached, ok := p.store.GetDoc(ctx, cand.RelPath, cand.Size, cand.MtimeNS, "ocr", ex.ID()); ok {
			return cached, true, false
		}
		extracted, err := ex.Extract(ctx, cand.AbsPath, opts)
		if err != nil {
			continue
		}
		extracted.ExtractKind = "ocr"
		// Normalize cache key engine to ex.ID() so lookups hit reliably.
		cacheCopy := *extracted
		cacheCopy.Engine = ex.ID()
		_ = p.store.PutDoc(ctx, cand.RelPath, cand.Size, cand.MtimeNS, &cacheCopy)
		return extracted, false, true
	}

	return nil, false, false
}
