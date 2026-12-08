package qumagie

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"filesearch/internal/config"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
	"filesearch/internal/query"

	_ "github.com/go-sql-driver/mysql"
)

// Provider queries QuMagie / Multimedia Console MariaDB s01 (read-only over Unix socket)
// to reuse existing face tags, 420-class AI object tags, 220k+ picture OCR records, and capture dates.
type Provider struct {
	mapper  *pathmap.Mapper
	enabled bool
	socket  string
	dsn     string

	mu       sync.RWMutex
	db       *sql.DB
	facetTTL time.Duration
	faces    cachedOptions
	objects  cachedOptions
	cameras  cachedOptions
}

type cachedOptions struct {
	items     []plugin.OptionItem
	fetchedAt time.Time
}

func New(cfg *config.Config, mapper *pathmap.Mapper) *Provider {
	dsn := fmt.Sprintf("%s:%s@unix(%s)/%s?charset=utf8mb4&parseTime=false&readTimeout=15s&timeout=3s",
		cfg.QuMagieUser, cfg.QuMagiePassword, cfg.QuMagieSocket, cfg.QuMagieDB)
	return &Provider{
		mapper:   mapper,
		enabled:  cfg.QuMagieEnabled,
		socket:   cfg.QuMagieSocket,
		dsn:      dsn,
		facetTTL: 5 * time.Minute,
	}
}

func (p *Provider) ID() string   { return "qumagie" }
func (p *Provider) Name() string { return "媒体 / QuMagie AI & OCR" }
func (p *Provider) Description() string {
	return "只读复用 QuMagie 本地库：毫秒级按拍摄年份、人物（含同框）、420 类 AI 物体与 22 万+图片 OCR 组合检索"
}
func (p *Provider) Order() int { return 30 }

func (p *Provider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db != nil {
		err := p.db.Close()
		p.db = nil
		return err
	}
	return nil
}

func (p *Provider) getDB(ctx context.Context) (*sql.DB, error) {
	if !p.enabled {
		return nil, fmt.Errorf("QuMagie 数据源已禁用")
	}
	if _, err := os.Stat(p.socket); err != nil {
		return nil, fmt.Errorf("未挂载 QuMagie socket (%s)", p.socket)
	}
	p.mu.RLock()
	db := p.db
	p.mu.RUnlock()
	if db != nil {
		return db, nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db != nil {
		return p.db, nil
	}
	conn, err := sql.Open("mysql", p.dsn)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(4)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(5 * time.Minute)
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := conn.PingContext(pingCtx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	p.db = conn
	return conn, nil
}

func (p *Provider) HealthCheck(ctx context.Context) plugin.ProviderHealth {
	if !p.enabled {
		return plugin.ProviderHealth{Available: false, Message: "配置已禁用 QuMagie 联查"}
	}
	db, err := p.getDB(ctx)
	if err != nil {
		return plugin.ProviderHealth{Available: false, Message: err.Error()}
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return plugin.ProviderHealth{Available: false, Message: err.Error()}
	}
	return plugin.ProviderHealth{Available: true}
}

func (p *Provider) SupportedFilterIDs() []string {
	return []string{
		"media_types",
		"qumagie_faces",
		"qumagie_objects",
		"qumagie_ocr_only",
		"year",
		"date_range",
		"qumagie_camera",
		"qumagie_favorite",
		"extensions",
		"size_range",
	}
}

func (p *Provider) SupportedSorts() []plugin.SortOption {
	return []plugin.SortOption{
		{Value: "time", Label: "拍摄时间"},
		{Value: "relevance", Label: "相关性"},
		{Value: "size", Label: "文件大小"},
		{Value: "name", Label: "文件名"},
	}
}

func (p *Provider) OptionSchema() []plugin.FieldSchema { return nil }

// ListFaces implements filters.QuMagieFacetSource.
func (p *Provider) ListFaces(ctx context.Context) ([]plugin.OptionItem, error) {
	p.mu.RLock()
	if time.Since(p.faces.fetchedAt) < p.facetTTL && len(p.faces.items) > 0 {
		out := p.faces.items
		p.mu.RUnlock()
		return out, nil
	}
	p.mu.RUnlock()

	db, err := p.getDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT fg.GroupId, COALESCE(fg.TagName, CONCAT('未命名#', fg.GroupId)) AS name, COUNT(DISTINCT mf.MediaId) AS cnt
		FROM faceGroupTable fg
		JOIN mediaFaceTable mf ON mf.GroupId = fg.GroupId
		WHERE fg.TagName IS NOT NULL AND fg.TagName != ''
		GROUP BY fg.GroupId, fg.TagName
		ORDER BY cnt DESC
		LIMIT 200
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []plugin.OptionItem
	for rows.Next() {
		var id, cnt int
		var name string
		if err := rows.Scan(&id, &name, &cnt); err == nil {
			items = append(items, plugin.OptionItem{Value: id, Label: name, Count: cnt})
		}
	}
	p.mu.Lock()
	p.faces = cachedOptions{items: items, fetchedAt: time.Now()}
	p.mu.Unlock()
	return items, nil
}

// ListObjects implements filters.QuMagieFacetSource.
func (p *Provider) ListObjects(ctx context.Context) ([]plugin.OptionItem, error) {
	p.mu.RLock()
	if time.Since(p.objects.fetchedAt) < p.facetTTL && len(p.objects.items) > 0 {
		out := p.objects.items
		p.mu.RUnlock()
		return out, nil
	}
	p.mu.RUnlock()

	db, err := p.getDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT c.ImgClassId, COALESCE(NULLIF(c.Description_zh_CN, ''), c.Description_en_US) AS label, COUNT(*) AS cnt
		FROM pictureImgClassMapping m
		JOIN pictureImgClass c ON c.ImgClassId = m.ImgClass
		GROUP BY c.ImgClassId, label
		ORDER BY cnt DESC
		LIMIT 450
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []plugin.OptionItem
	for rows.Next() {
		var id, cnt int
		var label string
		if err := rows.Scan(&id, &label, &cnt); err == nil && label != "" {
			items = append(items, plugin.OptionItem{Value: id, Label: label, Count: cnt})
		}
	}
	p.mu.Lock()
	p.objects = cachedOptions{items: items, fetchedAt: time.Now()}
	p.mu.Unlock()
	return items, nil
}

// ListCameras implements filters.QuMagieFacetSource.
func (p *Provider) ListCameras(ctx context.Context) ([]plugin.OptionItem, error) {
	p.mu.RLock()
	if time.Since(p.cameras.fetchedAt) < p.facetTTL && len(p.cameras.items) > 0 {
		out := p.cameras.items
		p.mu.RUnlock()
		return out, nil
	}
	p.mu.RUnlock()

	db, err := p.getDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT Model, COUNT(*) AS cnt
		FROM pictureTable
		WHERE InvalidFlag = 0 AND Model IS NOT NULL AND Model != ''
		GROUP BY Model
		ORDER BY cnt DESC
		LIMIT 100
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []plugin.OptionItem
	for rows.Next() {
		var model string
		var cnt int
		if err := rows.Scan(&model, &cnt); err == nil {
			items = append(items, plugin.OptionItem{Value: model, Label: model, Count: cnt})
		}
	}
	p.mu.Lock()
	p.cameras = cachedOptions{items: items, fetchedAt: time.Now()}
	p.mu.Unlock()
	return items, nil
}

func (p *Provider) Execute(ctx context.Context, cq *plugin.CompiledQuery, emit plugin.EventEmitter) error {
	db, err := p.getDB(ctx)
	if err != nil {
		return err
	}

	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{"stage": "qumagie_query", "message": "正在只读联查 QuMagie s01 媒体与 AI 元数据库..."},
	})

	wantPic, wantVid := true, true
	if pf, ok := cq.Filters["media_types"]; ok {
		if set, ok := pf.Value.(map[string]bool); ok && len(set) > 0 {
			wantPic = set["picture"]
			wantVid = set["video"]
		}
	}

	var hits []plugin.SearchHit
	if wantPic {
		picHits, err := p.queryPictures(ctx, db, cq)
		if err != nil {
			return err
		}
		hits = append(hits, picHits...)
	}
	if wantVid {
		vidHits, err := p.queryVideos(ctx, db, cq)
		if err != nil {
			return err
		}
		hits = append(hits, vidHits...)
	}

	common.SortHits(hits, cq.SortBy, cq.SortOrder)
	if len(hits) > cq.Limit {
		hits = hits[:cq.Limit]
	}

	emit(plugin.SearchEvent{
		Type: "stage",
		Data: map[string]any{
			"stage":         "qumagie_done",
			"scanned_files": len(hits),
			"candidates":    len(hits),
		},
	})

	for _, h := range hits {
		emit(plugin.SearchEvent{Type: "hit", Data: h})
	}
	return nil
}

func (p *Provider) queryPictures(ctx context.Context, db *sql.DB, cq *plugin.CompiledQuery) ([]plugin.SearchHit, error) {
	whereParts := []string{"m.InvalidFlag = 0", "d.InvalidFlag = 0"}
	var args []any

	// Directory prefix pushdown from selected roots.
	if dirSQL, dirArgs := p.buildRootPrefixSQL(cq.Roots); dirSQL != "" {
		whereParts = append(whereParts, dirSQL)
		args = append(args, dirArgs...)
	}

	// Push down all FilterPlugins implementing QuMagieSQLFilter.
	var fallbackFilters []plugin.ParsedFilter
	ocrOnly := false
	for id, pf := range cq.Filters {
		if id == "qumagie_ocr_only" {
			if b, ok := pf.Value.(bool); ok && b {
				ocrOnly = true
			}
		}
		if sqlBuilder, ok := pf.Plugin.(plugin.QuMagieSQLFilter); ok {
			clause, err := sqlBuilder.BuildQuMagieSQL(pf.Value, "picture")
			if err != nil {
				return nil, err
			}
			if clause != nil && clause.WhereSQL != "" {
				whereParts = append(whereParts, clause.WhereSQL)
				args = append(args, clause.Args...)
			}
		} else if id != "media_types" {
			fallbackFilters = append(fallbackFilters, pf)
		}
	}

	// Keyword pushdown: match filename, OCR text, AI object label, or face name.
	hasQuery := cq.Expr != nil && !cq.Expr.Empty()
	if hasQuery {
		if kwSQL, kwArgs := buildPictureKeywordSQL(cq.Expr, ocrOnly); kwSQL != "" {
			whereParts = append(whereParts, kwSQL)
			args = append(args, kwArgs...)
		}
	}

	fetchLimit := cq.Limit * 3
	if fetchLimit < 300 {
		fetchLimit = 300
	}
	if fetchLimit > 1500 {
		fetchLimit = 1500
	}

	sqlStr := fmt.Sprintf(`
		SELECT m.iPictureId, d.cFullPath, m.cFileName, COALESCE(m.iFileSize, 0),
		       COALESCE(m.DateModified, 0), COALESCE(m.YearMonthDay, ''),
		       COALESCE(m.Maker, ''), COALESCE(m.Model, ''),
		       COALESCE(m.iWidth, 0), COALESCE(m.iHeight, 0), COALESCE(m.iLike, 0)
		FROM pictureTable m
		JOIN dirTable d ON d.iDirId = m.iDirId
		WHERE %s
		ORDER BY m.YearMonthDay DESC, m.iPictureId DESC
		LIMIT %d
	`, strings.Join(whereParts, " AND "), fetchLimit)

	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type picRow struct {
		id           int64
		fullPath     string
		fileName     string
		logicalPath  string
		size         int64
		mtime        int64
		ymd          string
		maker, model string
		w, h, like   int
	}
	var rawRows []picRow
	var picIDs []int64

	for rows.Next() {
		var r picRow
		if err := rows.Scan(&r.id, &r.fullPath, &r.fileName, &r.size, &r.mtime, &r.ymd, &r.maker, &r.model, &r.w, &r.h, &r.like); err != nil {
			continue
		}
		logical, ok := p.mapper.FromQuMagie(r.fullPath, r.fileName)
		if !ok {
			continue
		}
		r.logicalPath = logical
		rawRows = append(rawRows, r)
		picIDs = append(picIDs, r.id)
	}
	if len(rawRows) == 0 {
		return nil, nil
	}

	// Batch-load faces, object labels, and OCR texts for matched picture IDs.
	facesByID := loadFacesForMedia(ctx, db, 1, picIDs)
	objsByID := loadObjectsForPictures(ctx, db, picIDs)
	ocrByID := loadOCRForPictures(ctx, db, picIDs)

	hits := make([]plugin.SearchHit, 0, len(rawRows))
	for _, r := range rawRows {
		ocrText := ocrByID[r.id]
		faceNames := facesByID[r.id]
		objNames := objsByID[r.id]

		// Final exact AST verification (crucial for multi-term AND / -exclude / regex).
		var sources []string
		var snippets []query.Snippet
		score := 30.0
		if hasQuery {
			ocrMatch := ocrText != "" && cq.Expr.Match(ocrText)
			nameMatch := !ocrOnly && cq.Expr.Match(r.fileName)
			tagText := strings.Join(faceNames, " ") + " " + strings.Join(objNames, " ")
			tagMatch := !ocrOnly && strings.TrimSpace(tagText) != "" && cq.Expr.Match(tagText)
			// Also allow combined multi-term match across filename + OCR + tags when not ocrOnly.
			combinedMatch := !ocrOnly && cq.Expr.Match(r.fileName+"\n"+ocrText+"\n"+tagText)

			if !ocrMatch && !nameMatch && !tagMatch && !combinedMatch {
				continue
			}
			if ocrMatch {
				sources = append(sources, "qumagie_ocr")
				score += 50
				snippets = append(snippets, cq.Expr.ExtractSnippets(ocrText, "qumagie_ocr", 2)...)
			}
			if nameMatch {
				sources = append(sources, "filename")
				score += 35
			}
			if tagMatch || (combinedMatch && len(sources) == 0) {
				sources = append(sources, "qumagie_ai")
				score += 25
			}
		} else {
			sources = []string{"qumagie_meta"}
		}

		// Run any non-pushdown fallback filters.
		if len(fallbackFilters) > 0 {
			cand := &plugin.Candidate{
				RelPath: r.logicalPath,
				Name:    r.fileName,
				Dir:     path.Dir(r.logicalPath),
				Ext:     common.ExtFromName(r.fileName),
				Size:    r.size,
				Mtime:   r.mtime,
			}
			passed := true
			for _, pf := range fallbackFilters {
				ok, _ := pf.Plugin.Match(ctx, cand, pf.Value)
				if !ok {
					passed = false
					break
				}
			}
			if !passed {
				continue
			}
		}

		ext := common.ExtFromName(r.fileName)
		displayTime := r.ymd
		displayLabel := "拍摄日期"
		if displayTime == "" && r.mtime > 0 {
			displayTime = time.Unix(r.mtime, 0).Format("2006-01-02")
			displayLabel = "修改时间"
		}

		var badges []plugin.Badge
		for _, fn := range faceNames {
			badges = append(badges, plugin.Badge{Type: "face", Label: fn})
		}
		for i, on := range objNames {
			if i >= 4 {
				break
			}
			badges = append(badges, plugin.Badge{Type: "object", Label: on})
		}
		if r.like > 0 {
			badges = append(badges, plugin.Badge{Type: "favorite", Label: "收藏"})
		}

		meta := map[string]any{
			"media_type": "picture",
			"taken_date": r.ymd,
		}
		if r.model != "" {
			meta["camera"] = strings.TrimSpace(r.maker + " " + r.model)
		}
		if r.w > 0 && r.h > 0 {
			meta["resolution"] = fmt.Sprintf("%dx%d", r.w, r.h)
		}
		if ocrText != "" {
			meta["ocr_text"] = ocrText
		}

		hits = append(hits, plugin.SearchHit{
			ID:               common.HitID(r.logicalPath),
			RelPath:          r.logicalPath,
			Name:             r.fileName,
			Dir:              path.Dir(r.logicalPath),
			Ext:              ext,
			Size:             r.size,
			Mtime:            r.mtime,
			DisplayTime:      displayTime,
			DisplayTimeLabel: displayLabel,
			Sources:          sources,
			Score:            score,
			PreviewKind:      common.PreviewKind(ext),
			Badges:           badges,
			Snippets:         snippets,
			Metadata:         meta,
		})
	}
	return hits, nil
}

func (p *Provider) queryVideos(ctx context.Context, db *sql.DB, cq *plugin.CompiledQuery) ([]plugin.SearchHit, error) {
	whereParts := []string{"m.InvalidFlag = 0", "d.InvalidFlag = 0"}
	var args []any

	if dirSQL, dirArgs := p.buildRootPrefixSQL(cq.Roots); dirSQL != "" {
		whereParts = append(whereParts, dirSQL)
		args = append(args, dirArgs...)
	}

	for id, pf := range cq.Filters {
		if id == "media_types" {
			continue
		}
		if sqlBuilder, ok := pf.Plugin.(plugin.QuMagieSQLFilter); ok {
			clause, err := sqlBuilder.BuildQuMagieSQL(pf.Value, "video")
			if err != nil {
				return nil, err
			}
			if clause != nil && clause.WhereSQL != "" {
				if clause.WhereSQL == "1 = 0" {
					return nil, nil
				}
				whereParts = append(whereParts, clause.WhereSQL)
				args = append(args, clause.Args...)
			}
		}
	}

	hasQuery := cq.Expr != nil && !cq.Expr.Empty()
	if hasQuery {
		terms := cq.Expr.PositiveTerms()
		if len(terms) > 0 {
			var parts []string
			for _, t := range terms {
				like := "%" + t + "%"
				parts = append(parts, "(m.cFileName LIKE ? OR EXISTS (SELECT 1 FROM mediaFaceTable mf JOIN faceGroupTable fg ON fg.GroupId = mf.GroupId WHERE mf.MediaType = 2 AND mf.MediaId = m.iVideoId AND fg.TagName LIKE ?))")
				args = append(args, like, like)
			}
			whereParts = append(whereParts, "("+strings.Join(parts, " OR ")+")")
		}
	}

	sqlStr := fmt.Sprintf(`
		SELECT m.iVideoId, d.cFullPath, m.cFileName, COALESCE(m.iFileSize, 0),
		       COALESCE(m.DateModified, 0), COALESCE(m.YearMonthDay, ''),
		       COALESCE(m.Duration, 0), COALESCE(m.iWidth, 0), COALESCE(m.iHeight, 0), COALESCE(m.iLike, 0)
		FROM videoTable m
		JOIN dirTable d ON d.iDirId = m.iDirId
		WHERE %s
		ORDER BY m.YearMonthDay DESC, m.iVideoId DESC
		LIMIT %d
	`, strings.Join(whereParts, " AND "), cq.Limit*2)

	rows, err := db.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type vidRow struct {
		id            int64
		fullPath      string
		fileName      string
		logicalPath   string
		size, mtime   int64
		ymd           string
		dur, w, h, lk int
	}
	var rawRows []vidRow
	var vidIDs []int64
	for rows.Next() {
		var r vidRow
		if err := rows.Scan(&r.id, &r.fullPath, &r.fileName, &r.size, &r.mtime, &r.ymd, &r.dur, &r.w, &r.h, &r.lk); err != nil {
			continue
		}
		logical, ok := p.mapper.FromQuMagie(r.fullPath, r.fileName)
		if !ok {
			continue
		}
		r.logicalPath = logical
		rawRows = append(rawRows, r)
		vidIDs = append(vidIDs, r.id)
	}
	if len(rawRows) == 0 {
		return nil, nil
	}

	facesByID := loadFacesForMedia(ctx, db, 2, vidIDs)
	hits := make([]plugin.SearchHit, 0, len(rawRows))
	for _, r := range rawRows {
		faceNames := facesByID[r.id]
		if hasQuery && !cq.Expr.Match(r.fileName+" "+strings.Join(faceNames, " ")) {
			continue
		}
		ext := common.ExtFromName(r.fileName)
		var badges []plugin.Badge
		for _, fn := range faceNames {
			badges = append(badges, plugin.Badge{Type: "face", Label: fn})
		}
		if r.lk > 0 {
			badges = append(badges, plugin.Badge{Type: "favorite", Label: "收藏"})
		}
		meta := map[string]any{
			"media_type": "video",
			"taken_date": r.ymd,
			"duration_s": r.dur,
		}
		if r.w > 0 && r.h > 0 {
			meta["resolution"] = fmt.Sprintf("%dx%d", r.w, r.h)
		}
		hits = append(hits, plugin.SearchHit{
			ID:               common.HitID(r.logicalPath),
			RelPath:          r.logicalPath,
			Name:             r.fileName,
			Dir:              path.Dir(r.logicalPath),
			Ext:              ext,
			Size:             r.size,
			Mtime:            r.mtime,
			DisplayTime:      r.ymd,
			DisplayTimeLabel: "拍摄日期",
			Sources:          []string{"qumagie_video"},
			Score:            40,
			PreviewKind:      common.PreviewKind(ext),
			Badges:           badges,
			Metadata:         meta,
		})
	}
	return hits, nil
}

func (p *Provider) buildRootPrefixSQL(roots []string) (string, []any) {
	if len(roots) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(roots))
	args := make([]any, 0, len(roots))
	for _, r := range roots {
		prefix, err := p.mapper.ToQuMagiePrefix(r)
		if err != nil {
			continue
		}
		parts = append(parts, "d.cFullPath LIKE ?")
		args = append(args, prefix+"%")
	}
	if len(parts) == 0 {
		return "", nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

func buildPictureKeywordSQL(expr *query.Expr, ocrOnly bool) (string, []any) {
	if expr == nil || expr.Empty() || expr.RegexMode {
		return "", nil
	}
	terms := expr.PositiveTerms()
	if len(terms) == 0 {
		return "", nil
	}
	// Pre-filter in SQL with OR across positive terms; exact AND / -NOT is verified in Go after aggregating OCR lines.
	var parts []string
	var args []any
	for _, t := range terms {
		like := "%" + t + "%"
		if ocrOnly {
			parts = append(parts, "EXISTS (SELECT 1 FROM pictureOcr o WHERE o.iPictureId = m.iPictureId AND o.Text LIKE ?)")
			args = append(args, like)
		} else {
			parts = append(parts, `(
				m.cFileName LIKE ?
				OR EXISTS (SELECT 1 FROM pictureOcr o WHERE o.iPictureId = m.iPictureId AND o.Text LIKE ?)
				OR EXISTS (SELECT 1 FROM pictureImgClassMapping cm JOIN pictureImgClass ic ON ic.ImgClassId = cm.ImgClass WHERE cm.iPictureId = m.iPictureId AND (ic.Description_zh_CN LIKE ? OR ic.Description_en_US LIKE ?))
				OR EXISTS (SELECT 1 FROM mediaFaceTable mf JOIN faceGroupTable fg ON fg.GroupId = mf.GroupId WHERE mf.MediaType = 1 AND mf.MediaId = m.iPictureId AND fg.TagName LIKE ?)
			)`)
			args = append(args, like, like, like, like, like)
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

func loadFacesForMedia(ctx context.Context, db *sql.DB, mediaType int, ids []int64) map[int64][]string {
	res := make(map[int64][]string)
	if len(ids) == 0 {
		return res
	}
	inSQL, args := int64InClause(ids)
	allArgs := append([]any{mediaType}, args...)
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`
		SELECT DISTINCT mf.MediaId, fg.TagName
		FROM mediaFaceTable mf
		JOIN faceGroupTable fg ON fg.GroupId = mf.GroupId
		WHERE mf.MediaType = ? AND mf.MediaId IN (%s) AND fg.TagName IS NOT NULL AND fg.TagName != ''
	`, inSQL), allArgs...)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if rows.Scan(&id, &name) == nil {
			res[id] = append(res[id], name)
		}
	}
	return res
}

func loadObjectsForPictures(ctx context.Context, db *sql.DB, ids []int64) map[int64][]string {
	res := make(map[int64][]string)
	if len(ids) == 0 {
		return res
	}
	inSQL, args := int64InClause(ids)
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`
		SELECT cm.iPictureId, COALESCE(NULLIF(ic.Description_zh_CN, ''), ic.Description_en_US)
		FROM pictureImgClassMapping cm
		JOIN pictureImgClass ic ON ic.ImgClassId = cm.ImgClass
		WHERE cm.iPictureId IN (%s)
		ORDER BY cm.Score DESC
	`, inSQL), args...)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var label string
		if rows.Scan(&id, &label) == nil && label != "" {
			res[id] = append(res[id], label)
		}
	}
	return res
}

func loadOCRForPictures(ctx context.Context, db *sql.DB, ids []int64) map[int64]string {
	res := make(map[int64]string)
	if len(ids) == 0 {
		return res
	}
	inSQL, args := int64InClause(ids)
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`
		SELECT iPictureId, Text
		FROM pictureOcr
		WHERE iPictureId IN (%s)
		ORDER BY iPictureId, Id
	`, inSQL), args...)
	if err != nil {
		return res
	}
	defer rows.Close()
	builders := make(map[int64]*strings.Builder)
	for rows.Next() {
		var id int64
		var txt string
		if rows.Scan(&id, &txt) == nil && txt != "" {
			b, ok := builders[id]
			if !ok {
				b = &strings.Builder{}
				builders[id] = b
			} else {
				b.WriteByte('\n')
			}
			b.WriteString(txt)
		}
	}
	for id, b := range builders {
		res[id] = b.String()
	}
	return res
}

func int64InClause(ids []int64) (string, []any) {
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	return strings.Join(ph, ","), args
}
