package cache

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"filesearch/internal/plugin"

	_ "modernc.org/sqlite"
)

// Store manages SQLite WAL persistence for lazy doc/OCR cache, presets, and search history.
type Store struct {
	db       *sql.DB
	maxBytes int64
}

// Stats summarizes lazy cache storage footprint.
type Stats struct {
	DocEntries   int64 `json:"doc_entries"`
	OCREntries   int64 `json:"ocr_entries"`
	TotalBytes   int64 `json:"total_bytes"`
	MaxBytes     int64 `json:"max_bytes"`
	PresetCount  int64 `json:"preset_count"`
	HistoryCount int64 `json:"history_count"`
}

// Preset stores a saved search configuration.
type Preset struct {
	ID          string               `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	Query       plugin.SearchRequest `json:"query"`
	CreatedAt   int64                `json:"created_at"`
	UpdatedAt   int64                `json:"updated_at"`
}

// HistoryItem stores a past search entry.
type HistoryItem struct {
	ID          int64                `json:"id"`
	ProviderID  string               `json:"provider_id"`
	QueryText   string               `json:"query_text"`
	Query       plugin.SearchRequest `json:"query"`
	ResultCount int                  `json:"result_count"`
	ElapsedMS   int64                `json:"elapsed_ms"`
	CreatedAt   int64                `json:"created_at"`
}

// TaskRun records one manual or scheduled background task execution (e.g., sist2 incremental scan).
type TaskRun struct {
	ID         int64  `json:"id"`
	PluginID   string `json:"plugin_id"`
	Trigger    string `json:"trigger"` // "manual" | "schedule"
	Status     string `json:"status"`  // "running" | "success" | "failed" | "cancelled"
	Summary    string `json:"summary"`
	LogTail    string `json:"log_tail"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
}

// Open initializes the SQLite WAL database at dbPath.
func Open(dbPath string, maxMB int64) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite WAL single-writer safety

	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	if maxMB <= 0 {
		maxMB = 200
	}
	return &Store{db: db, maxBytes: maxMB * 1024 * 1024}, nil
}

func migrate(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS doc_cache (
    rel_path      TEXT NOT NULL,
    file_size     INTEGER NOT NULL,
    mtime_ns      INTEGER NOT NULL,
    extract_kind  TEXT NOT NULL,
    engine        TEXT NOT NULL,
    doc_year      INTEGER,
    page_count    INTEGER NOT NULL DEFAULT 0,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    content_text  TEXT NOT NULL,
    byte_len      INTEGER NOT NULL,
    created_at    INTEGER NOT NULL,
    last_hit_at   INTEGER NOT NULL,
    PRIMARY KEY (rel_path, extract_kind, engine)
);
CREATE INDEX IF NOT EXISTS idx_doc_cache_lru ON doc_cache(last_hit_at);

CREATE TABLE IF NOT EXISTS search_presets (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    query_json  TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS search_history (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id  TEXT NOT NULL,
    query_text   TEXT NOT NULL,
    query_json   TEXT NOT NULL,
    result_count INTEGER NOT NULL DEFAULT 0,
    elapsed_ms   INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_search_history_time ON search_history(created_at DESC);

CREATE TABLE IF NOT EXISTS app_settings (
    key        TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_runs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    plugin_id   TEXT NOT NULL,
    trigger     TEXT NOT NULL,
    status      TEXT NOT NULL,
    summary     TEXT NOT NULL DEFAULT '',
    log_tail    TEXT NOT NULL DEFAULT '',
    started_at  INTEGER NOT NULL,
    finished_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_task_runs_plugin ON task_runs(plugin_id, started_at DESC);
`
	_, err := db.Exec(schema)
	return err
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// GetDoc returns a cached ExtractedDoc if file_size and mtime_ns still match.
func (s *Store) GetDoc(ctx context.Context, relPath string, size, mtimeNS int64, extractKind, engine string) (*plugin.ExtractedDoc, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	var (
		cSize   int64
		cMtime  int64
		docYear sql.NullInt64
		pages   int
		metaRaw string
		content string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT file_size, mtime_ns, doc_year, page_count, metadata_json, content_text
		FROM doc_cache
		WHERE rel_path = ? AND extract_kind = ? AND engine = ?
	`, relPath, extractKind, engine).Scan(&cSize, &cMtime, &docYear, &pages, &metaRaw, &content)
	if err != nil {
		return nil, false
	}
	if cSize != size || cMtime != mtimeNS {
		return nil, false
	}

	_, _ = s.db.ExecContext(ctx, `
		UPDATE doc_cache SET last_hit_at = ?
		WHERE rel_path = ? AND extract_kind = ? AND engine = ?
	`, time.Now().Unix(), relPath, extractKind, engine)

	doc := &plugin.ExtractedDoc{
		Text:        content,
		PageCount:   pages,
		Engine:      engine,
		ExtractKind: extractKind,
	}
	if docYear.Valid {
		y := int(docYear.Int64)
		doc.DocYear = &y
	}
	if metaRaw != "" && metaRaw != "{}" {
		var meta map[string]any
		if json.Unmarshal([]byte(metaRaw), &meta) == nil {
			doc.Metadata = meta
		}
	}
	return doc, true
}

// PutDoc upserts an extracted document into the lazy cache and evicts LRU entries if over maxBytes.
func (s *Store) PutDoc(ctx context.Context, relPath string, size, mtimeNS int64, doc *plugin.ExtractedDoc) error {
	if s == nil || s.db == nil || doc == nil {
		return nil
	}
	metaBytes, _ := json.Marshal(doc.Metadata)
	if len(metaBytes) == 0 || string(metaBytes) == "null" {
		metaBytes = []byte("{}")
	}
	var docYear any
	if doc.DocYear != nil {
		docYear = *doc.DocYear
	}
	now := time.Now().Unix()
	byteLen := len(doc.Text) + len(metaBytes)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO doc_cache (
			rel_path, file_size, mtime_ns, extract_kind, engine,
			doc_year, page_count, metadata_json, content_text,
			byte_len, created_at, last_hit_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(rel_path, extract_kind, engine) DO UPDATE SET
			file_size = excluded.file_size,
			mtime_ns = excluded.mtime_ns,
			doc_year = excluded.doc_year,
			page_count = excluded.page_count,
			metadata_json = excluded.metadata_json,
			content_text = excluded.content_text,
			byte_len = excluded.byte_len,
			last_hit_at = excluded.last_hit_at
	`, relPath, size, mtimeNS, doc.ExtractKind, doc.Engine, docYear, doc.PageCount, string(metaBytes), doc.Text, byteLen, now, now)
	if err != nil {
		return err
	}
	s.evictLRU(ctx)
	return nil
}

func (s *Store) evictLRU(ctx context.Context) {
	var total sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT SUM(byte_len) FROM doc_cache`).Scan(&total); err != nil || !total.Valid {
		return
	}
	if total.Int64 <= s.maxBytes {
		return
	}
	excess := total.Int64 - (s.maxBytes * 8 / 10)
	rows, err := s.db.QueryContext(ctx, `SELECT rel_path, extract_kind, engine, byte_len FROM doc_cache ORDER BY last_hit_at ASC LIMIT 200`)
	if err != nil {
		return
	}
	defer rows.Close()

	type key struct {
		path, kind, engine string
		size               int64
	}
	var toDelete []key
	var freed int64
	for rows.Next() && freed < excess {
		var k key
		if err := rows.Scan(&k.path, &k.kind, &k.engine, &k.size); err == nil {
			toDelete = append(toDelete, k)
			freed += k.size
		}
	}
	for _, k := range toDelete {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM doc_cache WHERE rel_path = ? AND extract_kind = ? AND engine = ?`, k.path, k.kind, k.engine)
	}
}

// CacheStats returns cache and table statistics.
func (s *Store) CacheStats(ctx context.Context) (Stats, error) {
	st := Stats{MaxBytes: s.maxBytes}
	if s == nil || s.db == nil {
		return st, nil
	}
	var total sql.NullInt64
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(byte_len), 0) FROM doc_cache`).Scan(&st.DocEntries, &total)
	if total.Valid {
		st.TotalBytes = total.Int64
	}
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM doc_cache WHERE extract_kind = 'ocr'`).Scan(&st.OCREntries)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_presets`).Scan(&st.PresetCount)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_history`).Scan(&st.HistoryCount)
	return st, nil
}

// ClearDocCache deletes all lazy extracted text and OCR cache entries.
func (s *Store) ClearDocCache(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM doc_cache`)
	return err
}

// ListPresets returns all saved presets ordered by updated_at desc.
func (s *Store) ListPresets(ctx context.Context) ([]Preset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, description, query_json, created_at, updated_at FROM search_presets ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Preset, 0)
	for rows.Next() {
		var p Preset
		var qraw string
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &qraw, &p.CreatedAt, &p.UpdatedAt); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(qraw), &p.Query)
		out = append(out, p)
	}
	return out, nil
}

// SavePreset inserts or updates a preset by ID or Name.
func (s *Store) SavePreset(ctx context.Context, p Preset) (Preset, error) {
	now := time.Now().Unix()
	if p.ID == "" {
		p.ID = newID()
		p.CreatedAt = now
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	raw, err := json.Marshal(p.Query)
	if err != nil {
		return p, err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO search_presets (id, name, description, query_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			description = excluded.description,
			query_json = excluded.query_json,
			updated_at = excluded.updated_at
	`, p.ID, p.Name, p.Description, string(raw), p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return p, err
	}
	_ = s.db.QueryRowContext(ctx, `SELECT id, created_at, updated_at FROM search_presets WHERE name = ?`, p.Name).
		Scan(&p.ID, &p.CreatedAt, &p.UpdatedAt)
	return p, nil
}

// DeletePreset deletes a preset by ID.
func (s *Store) DeletePreset(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM search_presets WHERE id = ?`, id)
	return err
}

// RecordHistory appends a search execution record and caps history to 50 items.
func (s *Store) RecordHistory(ctx context.Context, req plugin.SearchRequest, resultCount int, elapsedMS int64) {
	if s == nil || s.db == nil {
		return
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return
	}
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO search_history (provider_id, query_text, query_json, result_count, elapsed_ms, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, req.Provider, req.Query, string(raw), resultCount, elapsedMS, time.Now().Unix())
	_, _ = s.db.ExecContext(ctx, `
		DELETE FROM search_history WHERE id NOT IN (
			SELECT id FROM search_history ORDER BY created_at DESC LIMIT 50
		)
	`)
}

// ListHistory returns recent searches.
func (s *Store) ListHistory(ctx context.Context, limit int) ([]HistoryItem, error) {
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, provider_id, query_text, query_json, result_count, elapsed_ms, created_at
		FROM search_history ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]HistoryItem, 0)
	for rows.Next() {
		var h HistoryItem
		var qraw string
		if err := rows.Scan(&h.ID, &h.ProviderID, &h.QueryText, &qraw, &h.ResultCount, &h.ElapsedMS, &h.CreatedAt); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(qraw), &h.Query)
		out = append(out, h)
	}
	return out, nil
}

// ClearHistory removes all search history items.
func (s *Store) ClearHistory(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM search_history`)
	return err
}

// GetSetting loads a JSON-encoded setting value by key.
func (s *Store) GetSetting(ctx context.Context, key string, out any) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM app_settings WHERE key = ?`, key).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		return false, err
	}
	return true, nil
}

// SetSetting persists a JSON-encoded setting value by key.
func (s *Store) SetSetting(ctx context.Context, key string, val any) error {
	if s == nil || s.db == nil {
		return nil
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO app_settings (key, value_json, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			value_json = excluded.value_json,
			updated_at = excluded.updated_at
	`, key, string(raw), time.Now().Unix())
	return err
}

// InsertTaskRun records a new background task execution and returns its row ID.
func (s *Store) InsertTaskRun(ctx context.Context, run TaskRun) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO task_runs (plugin_id, trigger, status, summary, log_tail, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, run.PluginID, run.Trigger, run.Status, run.Summary, run.LogTail, run.StartedAt, run.FinishedAt)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	// Retain latest 30 runs per plugin.
	_, _ = s.db.ExecContext(ctx, `
		DELETE FROM task_runs WHERE plugin_id = ? AND id NOT IN (
			SELECT id FROM task_runs WHERE plugin_id = ? ORDER BY started_at DESC LIMIT 30
		)
	`, run.PluginID, run.PluginID)
	return id, nil
}

// UpdateTaskRun updates status, summary, log tail, and finish timestamp for an existing run.
func (s *Store) UpdateTaskRun(ctx context.Context, run TaskRun) error {
	if s == nil || s.db == nil || run.ID <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE task_runs SET status = ?, summary = ?, log_tail = ?, finished_at = ?
		WHERE id = ?
	`, run.Status, run.Summary, run.LogTail, run.FinishedAt, run.ID)
	return err
}

// MarkStaleRunsFailed cleans up any "running" rows left over after an abrupt restart.
func (s *Store) MarkStaleRunsFailed(ctx context.Context, pluginID string) {
	if s == nil || s.db == nil {
		return
	}
	_, _ = s.db.ExecContext(ctx, `
		UPDATE task_runs SET status = 'failed', summary = '进程重启中断', finished_at = ?
		WHERE plugin_id = ? AND status = 'running'
	`, time.Now().Unix(), pluginID)
}

// ListTaskRuns returns recent task execution records for a plugin.
func (s *Store) ListTaskRuns(ctx context.Context, pluginID string, limit int) ([]TaskRun, error) {
	if s == nil || s.db == nil {
		return []TaskRun{}, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, plugin_id, trigger, status, summary, log_tail, started_at, finished_at
		FROM task_runs WHERE plugin_id = ? ORDER BY started_at DESC LIMIT ?
	`, pluginID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskRun, 0)
	for rows.Next() {
		var r TaskRun
		if err := rows.Scan(&r.ID, &r.PluginID, &r.Trigger, &r.Status, &r.Summary, &r.LogTail, &r.StartedAt, &r.FinishedAt); err == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
