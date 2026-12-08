package filesystem

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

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
	mapper *pathmap.Mapper
}

func New(mapper *pathmap.Mapper) *Provider {
	return &Provider{mapper: mapper}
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

// ScanCandidates walks selected roots and yields candidates that pass StagePreScan & StageCandidate filters.
// Used both by filesystem search and by doc_content stage-1 funnel.
func (p *Provider) ScanCandidates(
	ctx context.Context,
	cq *plugin.CompiledQuery,
	matchFilename bool,
	matchFullPath bool,
	onCandidate func(c *plugin.Candidate) bool,
) (scanned int64, err error) {
	var (
		scannedCount atomic.Int64
		stopFlag     atomic.Bool
		wg           sync.WaitGroup
		mu           sync.Mutex
	)

	walkRoot := func(logicalRoot string) {
		defer wg.Done()
		absRoot, cleanedRoot, _, rErr := p.mapper.Resolve(logicalRoot, true)
		if rErr != nil {
			return
		}

		_ = filepath.WalkDir(absRoot, func(currAbs string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if stopFlag.Load() || ctx.Err() != nil {
				return filepath.SkipAll
			}

			if currAbs == absRoot {
				return nil
			}
			name := d.Name()
			if p.mapper.IsIgnored(name) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			relFromRoot, rErr := filepath.Rel(absRoot, currAbs)
			if rErr != nil {
				return nil
			}
			slashRel := filepath.ToSlash(relFromRoot)
			depth := strings.Count(slashRel, "/") + 1

			if d.IsDir() {
				if cq.ExcludeDirs[strings.ToLower(name)] {
					return filepath.SkipDir
				}
				if cq.MaxDepth > 0 && depth >= cq.MaxDepth {
					return filepath.SkipDir
				}
				return nil
			}

			// Skip symlinks pointing elsewhere during bulk walk.
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}

			scannedCount.Add(1)

			relLogical := cleanedRoot + "/" + slashRel
			if matchFilename && cq.Expr != nil && !cq.Expr.Empty() {
				target := name
				if matchFullPath {
					target = relLogical
				}
				if !cq.Expr.Match(target) {
					return nil
				}
			}

			info, iErr := d.Info()
			if iErr != nil {
				return nil
			}

			cand := &plugin.Candidate{
				RelPath: relLogical,
				AbsPath: currAbs,
				Name:    name,
				Dir:     path.Dir(relLogical),
				Ext:     common.ExtFromName(name),
				Size:    info.Size(),
				Mtime:   info.ModTime().Unix(),
				MtimeNS: info.ModTime().UnixNano(),
				Depth:   depth,
			}

			ok, fErr := common.MatchStage(ctx, cq, plugin.StageCandidate, cand)
			if fErr != nil || !ok {
				return nil
			}

			mu.Lock()
			keepGoing := onCandidate(cand)
			mu.Unlock()
			if !keepGoing {
				stopFlag.Store(true)
				return filepath.SkipAll
			}
			return nil
		})
	}

	for _, root := range cq.Roots {
		wg.Add(1)
		go walkRoot(root)
	}
	wg.Wait()

	return scannedCount.Load(), ctx.Err()
}

func (p *Provider) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	matchPath := common.OptionBool(cq.Options, "match_path", false)
	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{"stage": "scanning", "message": "正在实时扫描所选目录..."},
	})

	var (
		hits      []plugin.SearchHit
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

	scanned, err := p.ScanCandidates(ctx, cq, true, matchPath, func(c *plugin.Candidate) bool {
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

	for _, h := range hits {
		emit(plugin.SearchEvent{Type: "hit", Data: h})
	}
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
