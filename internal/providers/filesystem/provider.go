package filesystem

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filesearch/internal/cache"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
	"filesearch/internal/query"
)

// TreeNode represents a child directory for the lazy directory picker.
type TreeNode struct {
	Name        string `json:"name"`
	LogicalPath string `json:"logical_path"`
	HasChildren bool   `json:"has_children"`
}

// Provider implements fast, zero-index filename and metadata search over mounted shares.
type Provider struct {
	mapper      *pathmap.Mapper
	store       *cache.Store
	walkWorkers atomic.Int32
}

func New(mapper *pathmap.Mapper) *Provider {
	p := &Provider{mapper: mapper}
	p.walkWorkers.Store(defaultWalkWorkers)
	return p
}

// AttachStore loads persisted filesystem plugin settings from SQLite.
func (p *Provider) AttachStore(ctx context.Context, store *cache.Store) {
	p.store = store
	if store == nil {
		return
	}
	var saved map[string]any
	if ok, err := store.GetSetting(ctx, "plugin:filesystem", &saved); err == nil && ok {
		_ = p.applySettings(saved)
	}
}

func (p *Provider) SettingsSchema() []plugin.FieldSchema {
	minW := 1.0
	maxW := 16.0
	return []plugin.FieldSchema{
		{
			Key:          "walk_workers",
			Label:        "并发目录遍历线程数",
			Description:  "实时扫描目录时的并发 worker 数（N5105 建议 4～8，过大可能增加机械盘寻道争用）",
			Widget:       "number",
			DefaultValue: defaultWalkWorkers,
			Min:          &minW,
			Max:          &maxW,
		},
	}
}

func (p *Provider) GetSettings() map[string]any {
	return map[string]any{
		"walk_workers": int(p.walkWorkers.Load()),
	}
}

func (p *Provider) UpdateSettings(ctx context.Context, values map[string]any) error {
	if err := p.applySettings(values); err != nil {
		return err
	}
	if p.store != nil {
		return p.store.SetSetting(ctx, "plugin:filesystem", p.GetSettings())
	}
	return nil
}

func (p *Provider) applySettings(values map[string]any) error {
	if w := common.OptionInt(values, "walk_workers", int(p.walkWorkers.Load())); w > 0 {
		if w < 1 {
			w = 1
		}
		if w > 16 {
			w = 16
		}
		p.walkWorkers.Store(int32(w))
	}
	return nil
}

func (p *Provider) ID() string          { return "filesystem" }
func (p *Provider) Name() string        { return "文件名快搜" }
func (p *Provider) Description() string { return "实时遍历指定目录，毫秒级按文件名与属性组合筛选，零后台扫盘" }
func (p *Provider) Order() int          { return 10 }

func (p *Provider) HealthCheck(context.Context) plugin.ProviderHealth {
	roots := p.mapper.Roots()
	if len(roots) == 0 {
		return plugin.ProviderHealth{Available: false, Message: "未检测到已挂载的共享目录"}
	}
	return plugin.ProviderHealth{Available: true}
}

func (p *Provider) SupportedFilterIDs() []string {
	return []string{"categories", "extensions", "year", "date_range", "size_range", "exclude_dirs", "max_depth"}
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
	return []plugin.FieldSchema{
		{
			Key:          "match_path",
			Label:        "同时匹配完整路径",
			Description:  "开启后关键词也会匹配所在子目录名",
			Widget:       "toggle",
			DefaultValue: false,
		},
	}
}

// ListSubdirs returns immediate visible child directories under logicalPath.
func (p *Provider) ListSubdirs(logicalPath string) ([]TreeNode, error) {
	absPath, cleaned, _, err := p.mapper.Resolve(logicalPath, true)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(absPath)
	if err != nil {
		return nil, err
	}
	nodes := make([]TreeNode, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || p.mapper.IsIgnored(name) {
			continue
		}
		childAbs := filepath.Join(absPath, name)
		childLogical := path.Join(cleaned, name)
		nodes = append(nodes, TreeNode{
			Name:        name,
			LogicalPath: childLogical,
			HasChildren: hasAnySubdir(childAbs, p.mapper),
		})
	}
	sort.Slice(nodes, func(i, j int) bool {
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
	return nodes, nil
}

func hasAnySubdir(dir string, mapper *pathmap.Mapper) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	// Read at most 64 entries to keep tree browsing instant even on huge folders.
	entries, _ := f.ReadDir(64)
	for _, e := range entries {
		if e.IsDir() && !mapper.IsIgnored(e.Name()) {
			return true
		}
	}
	return false
}

const defaultWalkWorkers = 6

// ScanOptions configures concurrent directory traversal and early pruning.
type ScanOptions struct {
	MatchFilename bool
	MatchFullPath bool
	Workers       int
	PreStatFilter func(name, ext string) bool
	OnProgress    func(scanned int64)
}

type dirTask struct {
	absDir     string
	logicalDir string
	depth      int // depth of direct children inside absDir (root children = 1)
}

// ScanCandidates walks selected roots concurrently and yields candidates that pass StagePreScan & StageCandidate filters.
// Used both by filesystem search and by doc_content stage-1 funnel.
func (p *Provider) ScanCandidates(
	ctx context.Context,
	cq *plugin.CompiledQuery,
	matchFilename bool,
	matchFullPath bool,
	onCandidate func(c *plugin.Candidate) bool,
) (scanned int64, err error) {
	return p.ScanCandidatesWithOptions(ctx, cq, ScanOptions{
		MatchFilename: matchFilename,
		MatchFullPath: matchFullPath,
	}, onCandidate)
}

// ScanCandidatesWithOptions performs bounded concurrent BFS directory traversal with pre-stat pruning and progress updates.
func (p *Provider) ScanCandidatesWithOptions(
	ctx context.Context,
	cq *plugin.CompiledQuery,
	opts ScanOptions,
	onCandidate func(c *plugin.Candidate) bool,
) (scanned int64, err error) {
	workers := opts.Workers
	if workers <= 0 {
		workers = int(p.walkWorkers.Load())
		if workers <= 0 {
			workers = defaultWalkWorkers
		}
	}

	var (
		scannedCount atomic.Int64
		lastProgMS   atomic.Int64
		stopFlag     atomic.Bool
		candMu       sync.Mutex
		queueMu      sync.Mutex
		queue        []dirTask
		head         int
		inFlight     int
		done         bool
		cond         = sync.NewCond(&queueMu)
		wg           sync.WaitGroup
	)

	for _, logicalRoot := range cq.Roots {
		absRoot, cleanedRoot, _, rErr := p.mapper.Resolve(logicalRoot, true)
		if rErr != nil {
			continue
		}
		queue = append(queue, dirTask{
			absDir:     absRoot,
			logicalDir: cleanedRoot,
			depth:      1,
		})
		inFlight++
	}
	if inFlight == 0 {
		return 0, ctx.Err()
	}

	stopAll := func() {
		stopFlag.Store(true)
		queueMu.Lock()
		done = true
		queue = nil
		head = 0
		cond.Broadcast()
		queueMu.Unlock()
	}

	ctxWatchDone := make(chan struct{})
	defer close(ctxWatchDone)
	go func() {
		select {
		case <-ctx.Done():
			stopAll()
		case <-ctxWatchDone:
		}
	}()

	reportProgress := func(curr int64) {
		if opts.OnProgress == nil {
			return
		}
		now := time.Now().UnixMilli()
		prev := lastProgMS.Load()
		if now-prev >= 250 && lastProgMS.CompareAndSwap(prev, now) {
			opts.OnProgress(curr)
		}
	}

	processDir := func(task dirTask) {
		if stopFlag.Load() || ctx.Err() != nil {
			return
		}
		f, openErr := os.Open(task.absDir)
		if openErr != nil {
			return
		}
		// ReadDir(-1) skips per-directory sorting done by filepath.WalkDir/os.ReadDir.
		entries, readErr := f.ReadDir(-1)
		_ = f.Close()
		if readErr != nil && len(entries) == 0 {
			return
		}

		var subdirs []dirTask
		for _, d := range entries {
			if stopFlag.Load() || ctx.Err() != nil {
				return
			}
			name := d.Name()
			if p.mapper.IsIgnored(name) {
				continue
			}

			dType := d.Type()
			// Skip symlinks pointing elsewhere during bulk walk.
			if dType&fs.ModeSymlink != 0 {
				continue
			}

			var cachedInfo fs.FileInfo
			isDir := d.IsDir()
			if dType == 0 {
				// Filesystem returned DT_UNKNOWN: resolve type once via Lstat.
				info, iErr := d.Info()
				if iErr != nil {
					continue
				}
				if info.Mode()&fs.ModeSymlink != 0 {
					continue
				}
				isDir = info.IsDir()
				cachedInfo = info
			}

			if isDir {
				if cq.ExcludeDirs[strings.ToLower(name)] {
					continue
				}
				if cq.MaxDepth > 0 && task.depth >= cq.MaxDepth {
					continue
				}
				subdirs = append(subdirs, dirTask{
					absDir:     filepath.Join(task.absDir, name),
					logicalDir: task.logicalDir + "/" + name,
					depth:      task.depth + 1,
				})
				continue
			}

			currScanned := scannedCount.Add(1)
			if currScanned&63 == 0 {
				reportProgress(currScanned)
			}

			relLogical := task.logicalDir + "/" + name
			if opts.MatchFilename && cq.Expr != nil && !cq.Expr.Empty() {
				target := name
				if opts.MatchFullPath {
					target = relLogical
				}
				if !cq.Expr.Match(target) {
					continue
				}
			}

			ext := common.ExtFromName(name)
			if opts.PreStatFilter != nil && !opts.PreStatFilter(name, ext) {
				continue
			}
			if !matchPreStatFilters(ctx, cq, name, ext) {
				continue
			}

			info := cachedInfo
			if info == nil {
				var iErr error
				info, iErr = d.Info()
				if iErr != nil {
					continue
				}
			}
			if !info.Mode().IsRegular() {
				continue
			}

			cand := &plugin.Candidate{
				RelPath: relLogical,
				AbsPath: filepath.Join(task.absDir, name),
				Name:    name,
				Dir:     task.logicalDir,
				Ext:     ext,
				Size:    info.Size(),
				Mtime:   info.ModTime().Unix(),
				MtimeNS: info.ModTime().UnixNano(),
				Depth:   task.depth,
			}

			ok, fErr := common.MatchStage(ctx, cq, plugin.StageCandidate, cand)
			if fErr != nil || !ok {
				continue
			}

			candMu.Lock()
			keepGoing := !stopFlag.Load() && onCandidate(cand)
			candMu.Unlock()
			if !keepGoing {
				stopAll()
				return
			}
		}

		if len(subdirs) > 0 && !stopFlag.Load() && ctx.Err() == nil {
			queueMu.Lock()
			if !done && !stopFlag.Load() {
				queue = append(queue, subdirs...)
				inFlight += len(subdirs)
				cond.Broadcast()
			}
			queueMu.Unlock()
		}
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				queueMu.Lock()
				for head >= len(queue) && !done && !stopFlag.Load() {
					cond.Wait()
				}
				if done || stopFlag.Load() || head >= len(queue) {
					queueMu.Unlock()
					return
				}
				task := queue[head]
				queue[head] = dirTask{}
				head++
				if head == len(queue) {
					queue = queue[:0]
					head = 0
				} else if head > 1024 && head*2 >= len(queue) {
					queue = append(queue[:0], queue[head:]...)
					head = 0
				}
				queueMu.Unlock()

				processDir(task)

				queueMu.Lock()
				inFlight--
				if inFlight <= 0 || stopFlag.Load() {
					done = true
					queue = nil
					head = 0
					cond.Broadcast()
				}
				queueMu.Unlock()
			}
		}()
	}

	wg.Wait()
	return scannedCount.Load(), ctx.Err()
}

// matchPreStatFilters evaluates name/extension-only filters before incurring an lstat syscall.
func matchPreStatFilters(ctx context.Context, cq *plugin.CompiledQuery, name, ext string) bool {
	if len(cq.Filters) == 0 {
		return true
	}
	var stub *plugin.Candidate
	for _, id := range []string{"extensions", "categories"} {
		pf, ok := cq.Filters[id]
		if !ok {
			continue
		}
		if stub == nil {
			stub = &plugin.Candidate{Name: name, Ext: ext}
		}
		matched, err := pf.Plugin.Match(ctx, stub, pf.Value)
		if err != nil || !matched {
			return false
		}
	}
	return true
}

func (p *Provider) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	matchPath := common.OptionBool(cq.Options, "match_path", false)
	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{"stage": "scanning", "message": "正在并发扫描所选目录..."},
	})

	var (
		hits      = make([]plugin.SearchHit, 0)
		hitCount  atomic.Int64
		truncated bool
		limit     = cq.Limit
	)
	// Allow collecting up to limit*3 for proper sorting before truncating, capped at 3000.
	collectCap := limit * 3
	if collectCap < 500 {
		collectCap = 500
	}
	if collectCap > 3000 {
		collectCap = 3000
	}

	scanned, err := p.ScanCandidatesWithOptions(ctx, cq, ScanOptions{
		MatchFilename: true,
		MatchFullPath: matchPath,
		OnProgress: func(sc int64) {
			emit(plugin.SearchEvent{
				Type: "stage",
				Data: map[string]any{
					"stage":   "scanning",
					"message": fmt.Sprintf("正在并发扫描所选目录... 已扫描 %d 个文件，已命中 %d 条", sc, hitCount.Load()),
				},
			})
		},
	}, func(c *plugin.Candidate) bool {
		hit := common.HitFromCandidate(c, "filename")
		hit.Score = scoreFilename(c, cq.Expr)
		if cq.Expr != nil && !cq.Expr.Empty() {
			spans := cq.Expr.FindHighlightSpans(c.Name)
			if len(spans) > 0 {
				hit.Snippets = []query.Snippet{{
					Source:     "filename",
					Location:   "文件名",
					Text:       c.Name,
					Highlights: spans,
				}}
			} else if matchPath {
				pSpans := cq.Expr.FindHighlightSpans(c.RelPath)
				if len(pSpans) > 0 {
					hit.Snippets = []query.Snippet{{
						Source:     "filename",
						Location:   "路径",
						Text:       c.RelPath,
						Highlights: pSpans,
					}}
				}
			}
		}
		hits = append(hits, hit)
		hitCount.Add(1)
		// Stream hits immediately so large/cold directories show results without waiting for full walk.
		emit(plugin.SearchEvent{Type: "hit", Data: hit})
		if len(hits) >= collectCap {
			truncated = true
			return false
		}
		return true
	})
	if err != nil {
		return err
	}

	common.SortHits(hits, cq.SortBy, cq.SortOrder)
	if len(hits) > limit {
		hits = hits[:limit]
		truncated = true
	}

	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{
			"stage":         "scan_done",
			"scanned_files": scanned,
			"candidates":    len(hits),
			"truncated":     truncated,
		},
	})
	// Emit final sorted & truncated snapshot to replace live streaming order.
	emit(plugin.SearchEvent{Type: "snapshot", Data: hits})
	return nil
}

func scoreFilename(c *plugin.Candidate, expr *query.Expr) float64 {
	if expr == nil || expr.Empty() {
		return 10
	}
	nameLower := strings.ToLower(c.Name)
	rawLower := strings.ToLower(expr.Raw)
	if nameLower == rawLower {
		return 100
	}
	if strings.HasPrefix(nameLower, rawLower) {
		return 80
	}
	if strings.Contains(nameLower, rawLower) {
		return 60
	}
	return 40
}
