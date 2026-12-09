// Package sist2 adapts the sist2 SQLite HTTP API. Search never starts scans or OCR.
package sist2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/filters"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
	"filesearch/internal/query"
)

type Index struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Root        string `json:"root"`
	LogicalRoot string `json:"logical_root"`
}
type Provider struct {
	endpoint  string
	mapper    *pathmap.Mapper
	bindings  []Index
	configErr error
	client    *http.Client
	mgr       *Manager

	mu        sync.RWMutex
	cachedIdx []Index
	cachedAt  time.Time
	cacheTTL  time.Duration
}

func New(endpoint, bindingsFile string, mapper *pathmap.Mapper) *Provider {
	p := &Provider{
		endpoint: strings.TrimRight(endpoint, "/"),
		mapper:   mapper,
		client:   &http.Client{Timeout: 15 * time.Second},
		cacheTTL: 10 * time.Second,
	}
	if b, err := os.ReadFile(bindingsFile); err == nil {
		p.configErr = json.Unmarshal(b, &p.bindings)
	} else if !os.IsNotExist(err) {
		p.configErr = err
	}
	return p
}

// AttachManager wires persistent settings, scheduled incremental indexing, and optional embedded sist2 web supervision.
func (p *Provider) AttachManager(cfg *config.Config, store *cache.Store) {
	p.mgr = newManager(p, cfg, store, p.mapper)
	if p.mgr.managed() && p.endpoint == "" {
		p.endpoint = "http://" + p.mgr.bindAddr
	}
}

func (p *Provider) Start(ctx context.Context) {
	if p.mgr != nil {
		p.mgr.Start(ctx)
	}
}

func (p *Provider) Close() {
	if p.mgr != nil {
		p.mgr.Close()
	}
}

func (p *Provider) Status(ctx context.Context) StatusSnapshot {
	if p.mgr == nil {
		return StatusSnapshot{IndexFiles: []IndexFileInfo{}, History: []cache.TaskRun{}}
	}
	return p.mgr.Status(ctx)
}

func (p *Provider) TriggerJob(trigger string, onlyShares []string) error {
	if p.mgr == nil {
		return fmt.Errorf("sist2 管理器未初始化")
	}
	return p.mgr.TriggerJob(trigger, onlyShares)
}

func (p *Provider) StopJob() bool {
	if p.mgr == nil {
		return false
	}
	return p.mgr.StopJob()
}

func (p *Provider) InvalidateCache() {
	p.mu.Lock()
	p.cachedIdx = nil
	p.cachedAt = time.Time{}
	p.mu.Unlock()
}
func (*Provider) ID() string   { return "sist2" }
func (*Provider) Name() string { return "sist2 索引搜索" }
func (*Provider) Description() string {
	return "查询已建立的正文 / OCR 索引；不会现场解析或扫描。新文件需更新索引，中文短词命中取决于索引分词。"
}
func (*Provider) Order() int { return 25 }
func (*Provider) SupportedFilterIDs() []string {
	return []string{"categories", "extensions", "year", "date_range", "size_range", "exclude_dirs", "max_depth"}
}
func (*Provider) SupportedSorts() []plugin.SortOption {
	return []plugin.SortOption{{Value: "relevance", Label: "相关性"}, {Value: "time", Label: "修改时间"}, {Value: "size", Label: "文件大小"}, {Value: "name", Label: "文件名"}}
}
func (*Provider) QueryCapabilities() plugin.QueryCapabilities {
	return plugin.QueryCapabilities{Hint: "输入关键词查询索引；空格分开多个词，| 表示任一，-词表示排除"}
}
func (p *Provider) OptionSchema() []plugin.FieldSchema {
	p.mu.RLock()
	source := p.cachedIdx
	p.mu.RUnlock()
	if len(source) == 0 {
		source = p.bindings
	}
	opts := make([]plugin.OptionItem, 0, len(source))
	for _, idx := range source {
		label := idx.Name
		if label == "" {
			label = idx.LogicalRoot
		}
		opts = append(opts, plugin.OptionItem{Value: strconv.Itoa(idx.ID), Label: label})
	}
	return []plugin.FieldSchema{{
		Key:          "index_id",
		Label:        "搜索索引",
		Widget:       "select",
		Placeholder:  "所有已接入索引",
		DefaultValue: "",
		Options:      opts,
		Description:  "仅查询现有索引；扫描和 OCR 在 sist2 中管理",
	}}
}
func (p *Provider) request(ctx context.Context, method, route string, body any, out any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.endpoint+route, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("sist2 连接失败: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("sist2 HTTP %d（请检查版本、认证和索引状态）", res.StatusCode)
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out); err != nil {
		return fmt.Errorf("sist2 响应无效: %w", err)
	}
	return nil
}
func (p *Provider) indexes(ctx context.Context) ([]Index, error) {
	if p.endpoint == "" {
		return nil, fmt.Errorf("尚未连接 sist2；配置 FILESEARCH_SIST2_URL 后可用")
	}
	if p.configErr != nil {
		return nil, fmt.Errorf("索引映射配置无效: %w", p.configErr)
	}
	p.mu.RLock()
	if len(p.cachedIdx) > 0 && time.Since(p.cachedAt) < p.cacheTTL {
		out := append([]Index(nil), p.cachedIdx...)
		p.mu.RUnlock()
		return out, nil
	}
	p.mu.RUnlock()

	var info struct {
		Backend string  `json:"searchBackend"`
		Indices []Index `json:"indices"`
	}
	if err := p.request(ctx, "GET", "/i", nil, &info); err != nil {
		p.mu.Lock()
		p.cachedIdx = nil
		p.mu.Unlock()
		return nil, err
	}
	if info.Backend != "sqlite" {
		return nil, fmt.Errorf("当前适配器需要 sist2 SQLite 后端")
	}
	var result []Index
	for _, idx := range info.Indices {
		for _, b := range p.bindings {
			if b.ID == idx.ID {
				idx.LogicalRoot = b.LogicalRoot
				if b.Name != "" {
					idx.Name = b.Name
				}
				break
			}
		}
		if idx.LogicalRoot == "" {
			idx.LogicalRoot, _ = p.mapper.ToLogical(strings.TrimRight(idx.Root, "/"))
		}
		if idx.LogicalRoot == "" {
			continue
		}
		_, clean, _, err := p.mapper.Resolve(idx.LogicalRoot, true)
		if err != nil {
			continue
		}
		idx.LogicalRoot = clean
		result = append(result, idx)
	}
	if len(result) == 0 {
		p.mu.Lock()
		p.cachedIdx = nil
		p.mu.Unlock()
		return nil, fmt.Errorf("没有可映射的索引；请配置 sist2-indexes.json 中的 logical_root")
	}
	p.mu.Lock()
	p.cachedIdx = append([]Index(nil), result...)
	p.cachedAt = time.Now()
	p.mu.Unlock()
	return result, nil
}
func (p *Provider) HealthCheck(ctx context.Context) plugin.ProviderHealth {
	if p.mgr != nil && p.mgr.managed() {
		p.mgr.webMu.Lock()
		webErr := p.mgr.webErr
		p.mgr.webMu.Unlock()
		if webErr != "" {
			return plugin.ProviderHealth{Message: webErr}
		}
	}
	run, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	idx, err := p.indexes(run)
	if err != nil {
		return plugin.ProviderHealth{Message: err.Error()}
	}
	return plugin.ProviderHealth{Available: true, Message: func() string {
		names := []string{}
		for _, i := range idx {
			names = append(names, i.Name+"（"+i.LogicalRoot+"）")
		}
		return "已连接索引：" + strings.Join(names, "、") + "；搜索不会触发更新"
	}()}
}

// Translate the common boolean syntax to escaped FTS5 phrases; never forward raw input as FTS syntax.
func ftsQuery(expr *query.Expr) (string, error) {
	if expr == nil || expr.Empty() {
		return "", nil
	}
	if expr.RegexMode || expr.CaseSensitive {
		return "", fmt.Errorf("sist2 不支持正则或区分大小写")
	}
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	var groups []string
	for _, clause := range expr.OrClauses {
		var terms []string
		for _, term := range clause {
			terms = append(terms, quote(term))
		}
		groups = append(groups, "("+strings.Join(terms, " AND ")+")")
	}
	if len(groups) == 0 && len(expr.Excludes) > 0 {
		return "", fmt.Errorf("索引搜索使用排除词时，请同时输入至少一个要查找的关键词")
	}
	q := "(" + strings.Join(groups, " OR ") + ")"
	for _, ex := range expr.Excludes {
		q = "(" + q + " NOT " + quote(ex) + ")"
	}
	return q, nil
}

type rawHit struct {
	ID     string `json:"_id"`
	Source struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		Extension string `json:"extension"`
		Size      int64  `json:"size"`
		Mtime     int64  `json:"mtime"`
		Parent    any    `json:"parent"`
	} `json:"_source"`
	Sort      []string                   `json:"sort"`
	Highlight map[string]json.RawMessage `json:"highlight"`
}
type searchResponse struct {
	Hits struct {
		Hits []rawHit `json:"hits"`
	} `json:"hits"`
}

func (p *Provider) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	indexes, err := p.indexes(ctx)
	if err != nil {
		return err
	}
	for id, f := range cq.Filters {
		fallback := false
		for _, stage := range f.Plugin.Stages() {
			if stage == plugin.StageCandidate {
				fallback = true
			}
		}
		if !fallback {
			return fmt.Errorf("sist2 无法执行筛选 %s", id)
		}
	}
	q, err := ftsQuery(cq.Expr)
	if err != nil {
		return err
	}
	selected, _ := cq.Options["index_id"].(string)
	if selected == "" {
		selected = "all"
	}
	if selected != "all" {
		found := false
		for _, idx := range indexes {
			if strconv.Itoa(idx.ID) == selected {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("所选索引不存在或不在允许的共享目录内")
		}
	}
	emit(plugin.SearchEvent{Type: "stage", Data: map[string]any{"message": "正在查询 sist2 已有索引，不执行现场 OCR..."}})
	var hits []plugin.SearchHit
	seen := map[string]bool{}
	scanned := 0
	partial := false
	skipped := 0
	for _, idx := range indexes {
		if selected != "all" && selected != strconv.Itoa(idx.ID) {
			continue
		}
		var paths []string
		whole := false
		var roots []string
		for _, root := range cq.Roots {
			if within(idx.LogicalRoot, root) {
				whole = true
				roots = append(roots, idx.LogicalRoot)
			} else if within(root, idx.LogicalRoot) {
				paths = append(paths, strings.TrimPrefix(root, idx.LogicalRoot+"/"))
				roots = append(roots, root)
			}
		}
		if len(roots) == 0 {
			continue
		}
		sortField := map[string]string{"relevance": "score", "time": "mtime", "name": "name", "size": "size"}[cq.SortBy]
		if sortField == "" || (sortField == "score" && q == "") {
			sortField = "mtime"
		}
		req := map[string]any{"sort": sortField, "sortAsc": cq.SortOrder == "asc", "pageSize": 100, "indexIds": []int{idx.ID}, "highlight": true, "highlightContextSize": 40, "searchInPath": false}
		if sortField == "score" {
			req["sortAsc"] = cq.SortOrder != "asc"
		} // SQLite bm25 uses smaller ranks for better matches.
		if q != "" {
			req["query"] = q
		}
		if !whole && len(paths) > 0 {
			req["paths"] = paths
		}
		if f, ok := cq.Filters["size_range"]; ok {
			v := f.Value.(filters.SizeRangeValue)
			if v.Min != nil {
				req["sizeMin"] = *v.Min
			}
			if v.Max != nil {
				req["sizeMax"] = *v.Max
			}
		}
		var dateMin, dateMax *int64
		if f, ok := cq.Filters["date_range"]; ok {
			v := f.Value.(filters.DateRangeValue)
			if v.From != nil {
				ts := v.From.Unix()
				dateMin = &ts
			}
			if v.To != nil {
				ts := v.To.Unix()
				dateMax = &ts
			}
		}
		if f, ok := cq.Filters["year"]; ok {
			if set, ok := f.Value.(map[int]bool); ok && len(set) > 0 {
				minY, maxY := 9999, 0
				for y := range set {
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
				yStart := time.Date(minY, 1, 1, 0, 0, 0, 0, time.Local).Unix()
				yEnd := time.Date(maxY, 12, 31, 23, 59, 59, 0, time.Local).Unix()
				if dateMin == nil || yStart > *dateMin {
					dateMin = &yStart
				}
				if dateMax == nil || yEnd < *dateMax {
					dateMax = &yEnd
				}
			}
		}
		if dateMin != nil {
			req["dateMin"] = *dateMin
		}
		if dateMax != nil {
			req["dateMax"] = *dateMax
		}
		accepted := 0
		lastCursor := ""
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var page searchResponse
			if err = p.request(ctx, "POST", "/fts/search", req, &page); err != nil {
				return err
			}
			rows := page.Hits.Hits
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				scanned++
				hit, ok, err := p.convert(ctx, idx, roots, cq, row)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				if seen[hit.RelPath] {
					continue
				}
				seen[hit.RelPath] = true
				hits = append(hits, hit)
				accepted++
			}
			if len(rows) < 100 {
				break
			}
			if accepted > cq.Limit {
				partial = true
				break
			}
			if scanned >= 20000 {
				partial = true
				skipped++
				break
			}
			cursor := rows[len(rows)-1].Sort
			key := strings.Join(cursor, "\x00")
			if len(cursor) != 2 || key == lastCursor {
				return fmt.Errorf("sist2 分页游标无效，未能完成搜索")
			}
			lastCursor = key
			req["after"] = cursor
		}
	}
	common.SortHits(hits, cq.SortBy, cq.SortOrder)
	if len(hits) > cq.Limit {
		hits = hits[:cq.Limit]
		partial = true
	}
	if partial {
		data := map[string]any{"truncated": true}
		if skipped > 0 {
			data["warning"] = "索引候选达到安全上限，结果不完整；请缩小目录或增加关键词"
		}
		emit(plugin.SearchEvent{Type: "stage", Data: data})
	}
	for _, hit := range hits {
		emit(plugin.SearchEvent{Type: "hit", Data: hit})
	}
	return nil
}
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimRight(root, "/")+"/")
}
func (p *Provider) convert(ctx context.Context, idx Index, roots []string, cq *plugin.CompiledQuery, row rawHit) (plugin.SearchHit, bool, error) {
	s := row.Source
	if s.Parent != nil {
		return plugin.SearchHit{}, false, nil
	} // archive members have no directly previewable NAS file
	// Reject traversal before path.Join can erase it.
	for _, component := range []string{s.Path, s.Name, s.Extension} {
		for _, seg := range strings.Split(strings.ReplaceAll(component, "\\", "/"), "/") {
			if seg == ".." {
				return plugin.SearchHit{}, false, nil
			}
		}
	}
	if strings.ContainsAny(s.Name, "/\\") || strings.ContainsAny(s.Extension, "/\\") {
		return plugin.SearchHit{}, false, nil
	}
	name := s.Name
	if s.Extension != "" {
		name += "." + s.Extension
	}
	logical := path.Join(idx.LogicalRoot, s.Path, name)
	inScope := false
	depth := 0
	for _, root := range roots {
		if within(logical, root) {
			inScope = true
			depth = strings.Count(strings.TrimPrefix(logical, root+"/"), "/") + 1
			break
		}
	}
	if !inScope {
		return plugin.SearchHit{}, false, nil
	}
	parts := strings.Split(strings.TrimPrefix(logical, "/"), "/")
	for i, part := range parts {
		if p.mapper.IsIgnored(part) || (i < len(parts)-1 && cq.ExcludeDirs[strings.ToLower(part)]) {
			return plugin.SearchHit{}, false, nil
		}
	}
	if cq.MaxDepth > 0 && depth > cq.MaxDepth {
		return plugin.SearchHit{}, false, nil
	}
	abs, _, _, err := p.mapper.Resolve(logical, false)
	if err != nil {
		return plugin.SearchHit{}, false, nil
	}
	c := &plugin.Candidate{Name: name, RelPath: logical, AbsPath: abs, Dir: path.Dir(logical), Ext: common.ExtFromName(name), Size: s.Size, Mtime: s.Mtime, Depth: depth}
	// Evaluate StageCandidate filters against index metadata before incurring EvalSymlinks + os.Stat disk I/O.
	if s.Mtime != 0 {
		ok, err := common.MatchStage(ctx, cq, plugin.StageCandidate, c)
		if !ok || err != nil {
			return plugin.SearchHit{}, false, err
		}
	}
	abs, _, _, err = p.mapper.Resolve(logical, true)
	if err != nil {
		return plugin.SearchHit{}, false, nil
	}
	info, err := os.Stat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return plugin.SearchHit{}, false, nil
	}
	c.AbsPath = abs
	if s.Mtime == 0 {
		c.Mtime = info.ModTime().Unix()
		ok, err := common.MatchStage(ctx, cq, plugin.StageCandidate, c)
		if !ok || err != nil {
			return plugin.SearchHit{}, false, err
		}
	}
	hit := common.HitFromCandidate(c, "sist2")
	hit.SourceLabels = map[string]string{"sist2": "sist2 索引"}
	hit.Score = 70
	hit.Badges = []plugin.Badge{{Type: "source", Label: "已建索引"}}
	hit.Metadata["index"] = idx.Name
	if cq.SortBy == "relevance" && len(row.Sort) > 0 && cq.Expr != nil && !cq.Expr.Empty() {
		if rank, err := strconv.ParseFloat(row.Sort[0], 64); err == nil {
			// SQLite FTS5 bm25() returns negative scores where more negative means better relevance.
			// Normalize monotonically into [55, 95) so sist2 ranks fairly alongside filename/QuMagie in unified mode.
			mag := -rank
			if mag < 0 {
				mag = 0
			}
			hit.Score = 55.0 + 40.0*(mag/(mag+5.0))
		}
	}
	if raw, ok := row.Highlight["content"]; ok {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			var arr []string
			if json.Unmarshal(raw, &arr) == nil {
				text = strings.Join(arr, " … ")
			}
		}
		clean, spans := extractSist2Highlight(text, cq.Expr)
		if clean != "" {
			hit.Snippets = []query.Snippet{{Source: "sist2", Location: "索引正文 / OCR", Text: clean, Highlights: spans}}
		}
	}
	return hit, true, nil
}

// extractSist2Highlight converts sist2's <mark>...</mark> snippet markup into plain text + rune highlight spans
// without stripping literal '<...>' text from code or documents.
func extractSist2Highlight(raw string, expr *query.Expr) (string, [][2]int) {
	if raw == "" {
		return "", nil
	}
	var out strings.Builder
	var spans [][2]int
	runePos := 0
	inMark := false
	markStart := 0
	i := 0
	for i < len(raw) {
		rest := raw[i:]
		if len(rest) >= 6 && strings.EqualFold(rest[:6], "<mark>") {
			if !inMark {
				inMark = true
				markStart = runePos
			}
			i += 6
			continue
		}
		if len(rest) >= 7 && strings.EqualFold(rest[:7], "</mark>") {
			if inMark {
				if runePos > markStart {
					spans = append(spans, [2]int{markStart, runePos})
				}
				inMark = false
			}
			i += 7
			continue
		}
		nextOpen := indexFold(rest, "<mark>")
		nextClose := indexFold(rest, "</mark>")
		step := len(rest)
		if nextOpen >= 0 && nextOpen < step {
			step = nextOpen
		}
		if nextClose >= 0 && nextClose < step {
			step = nextClose
		}
		if step == 0 {
			step = 1
		}
		seg := html.UnescapeString(rest[:step])
		out.WriteString(seg)
		runePos += utf8.RuneCountInString(seg)
		i += step
	}
	if inMark && runePos > markStart {
		spans = append(spans, [2]int{markStart, runePos})
	}
	clean := out.String()
	if len(spans) == 0 && expr != nil {
		spans = expr.FindHighlightSpans(clean)
	}
	return clean, spans
}

func indexFold(s, needle string) int {
	n := len(needle)
	if n == 0 || len(s) < n {
		return -1
	}
	for i := 0; i <= len(s)-n; i++ {
		if strings.EqualFold(s[i:i+n], needle) {
			return i
		}
	}
	return -1
}
