package plugin

import (
	"context"

	"filesearch/internal/query"
)

// OptionItem describes a selectable option in dynamic or static filter widgets.
type OptionItem struct {
	Value any    `json:"value"`
	Label string `json:"label"`
	Count int    `json:"count,omitempty"`
	Group string `json:"group,omitempty"`
}

// FieldSchema instructs the Vue frontend how to render a filter or provider option widget.
type FieldSchema struct {
	Key          string       `json:"key"`
	Label        string       `json:"label"`
	Description  string       `json:"description,omitempty"`
	Widget       string       `json:"widget"` // "chips"|"tags"|"select"|"multi_select"|"multi_select_mode"|"date_range"|"size_range"|"number"|"number_range"|"toggle"|"text"
	Placeholder  string       `json:"placeholder,omitempty"`
	DefaultValue any          `json:"default_value,omitempty"`
	Options      []OptionItem `json:"options,omitempty"`
	Modes        []OptionItem `json:"modes,omitempty"` // for multi_select_mode, e.g. any / all
	Min          *float64     `json:"min,omitempty"`
	Max          *float64     `json:"max,omitempty"`
}

// SortOption describes an available sort field for a provider.
type SortOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ProviderHealth reports live availability of a SearchProvider.
type ProviderHealth struct {
	Available bool   `json:"available"`
	Message   string `json:"message,omitempty"`
}

// FilterStage declares when a filter can be evaluated.
type FilterStage string

const (
	StagePreScan     FilterStage = "pre_scan"
	StageCandidate   FilterStage = "candidate"
	StagePostExtract FilterStage = "post_extract"
	StagePushdown    FilterStage = "pushdown"
)

// Badge renders a visual metadata tag on a SearchHit card.
type Badge struct {
	Type  string `json:"type"` // "source"|"face"|"object"|"year"|"ocr"|"camera"|"favorite"
	Label string `json:"label"`
}

// SearchHit is the unified result item returned by all SearchProviders.
type SearchHit struct {
	ID               string            `json:"id"`
	RelPath          string            `json:"rel_path"`
	Name             string            `json:"name"`
	Dir              string            `json:"dir"`
	Ext              string            `json:"ext"`
	Size             int64             `json:"size"`
	Mtime            int64             `json:"mtime"`
	DisplayTime      string            `json:"display_time"`
	DisplayTimeLabel string            `json:"display_time_label"`
	SourceLabels     map[string]string `json:"source_labels,omitempty"`
	Sources          []string          `json:"sources"`
	Score            float64           `json:"score"`
	PreviewKind      string            `json:"preview_kind"` // "image"|"pdf"|"text"|"video"|"other"
	Badges           []Badge           `json:"badges,omitempty"`
	Snippets         []query.Snippet   `json:"snippets,omitempty"`
	Metadata         map[string]any    `json:"metadata,omitempty"`
	SMBPath          string            `json:"smb_path,omitempty"`
}

// Candidate carries file and optional extracted metadata across filter stages.
type Candidate struct {
	RelPath   string
	AbsPath   string
	Name      string
	Dir       string
	Ext       string
	Size      int64
	Mtime     int64
	MtimeNS   int64
	Depth     int
	Extracted *ExtractedDoc
	Metadata  map[string]any
}

// ExtractedDoc is the normalized output of any ExtractorPlugin.
type ExtractedDoc struct {
	Text        string         `json:"text"`
	PageCount   int            `json:"page_count"`
	DocYear     *int           `json:"doc_year,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	Engine      string         `json:"engine"`
	ExtractKind string         `json:"extract_kind"` // "text"|"ocr"|"meta"
}

// ExtractOptions controls per-search extraction/OCR behavior.
type ExtractOptions struct {
	EnableOCR   bool
	OCRMaxPages int
	NeedDocYear bool
}

// SearchRequest is the extensible incoming JSON request.
type SearchRequest struct {
	Provider      string         `json:"provider"`
	Roots         []string       `json:"roots"`
	Query         string         `json:"query"`
	Regex         bool           `json:"regex"`
	CaseSensitive bool           `json:"case_sensitive"`
	Filters       map[string]any `json:"filters"`
	Options       map[string]any `json:"options"`
	SortBy        string         `json:"sort_by"`
	SortOrder     string         `json:"sort_order"`
	Limit         int            `json:"limit"`
	TimeoutSec    int            `json:"timeout_sec,omitempty"`
}

// ParsedFilter holds a validated filter plugin and its strongly-typed parsed value.
type ParsedFilter struct {
	Plugin FilterPlugin
	Value  any
}

// CompiledQuery is passed to SearchProviders after validation and path normalization.
type CompiledQuery struct {
	Request     SearchRequest
	Roots       []string
	Expr        *query.Expr
	Filters     map[string]ParsedFilter
	Options     map[string]any
	SortBy      string
	SortOrder   string
	Limit       int
	ExcludeDirs map[string]bool
	MaxDepth    int // 0 = unlimited
}

// SearchEvent is streamed via SSE or collected by synchronous search.
type SearchEvent struct {
	Type string `json:"type"` // "stage"|"progress"|"hit"|"done"|"error"
	Data any    `json:"data"`
}

// EventEmitter delivers search events in real time.
type EventEmitter func(ev SearchEvent)

// FilterPlugin represents a self-describing, extensible search filter condition.
type FilterPlugin interface {
	ID() string
	Label() string
	Group() string // "file" | "content" | "media" | "custom"
	Order() int
	Stages() []FilterStage
	ApplicableProviders() []string // ["*"] or list of provider IDs
	Schema() FieldSchema
	HasDynamicOptions() bool
	DynamicOptions(ctx context.Context) ([]OptionItem, error)
	Parse(raw any) (any, error)
	Match(ctx context.Context, item *Candidate, parsed any) (bool, error)
}

// QuMagieSQLClause describes a SQL WHERE fragment pushed down to MariaDB s01.
type QuMagieSQLClause struct {
	WhereSQL  string
	Args      []any
	NeedJoins []string // e.g., "ocr", "class"
}

// QuMagieSQLFilter is an optional interface FilterPlugins can implement for SQL pushdown.
type QuMagieSQLFilter interface {
	BuildQuMagieSQL(parsed any, mediaType string) (*QuMagieSQLClause, error)
}

// SearchProvider represents an extensible search capability / data source.
type SearchProvider interface {
	ID() string
	Name() string
	Description() string
	Order() int
	HealthCheck(ctx context.Context) ProviderHealth
	SupportedFilterIDs() []string
	SupportedSorts() []SortOption
	OptionSchema() []FieldSchema
	Execute(ctx context.Context, cq *CompiledQuery, emit EventEmitter) error
}

// ExtractorPlugin extracts searchable text and metadata from a file on demand.
type ExtractorPlugin interface {
	ID() string
	Name() string
	Priority() int // Higher wins when multiple extractors match
	NeedsOCR() bool
	Extensions() []string
	Available() bool
	CanHandle(ext string, opts ExtractOptions) bool
	Extract(ctx context.Context, absPath string, opts ExtractOptions) (*ExtractedDoc, error)
}

// EnricherPlugin post-processes SearchHits before emission (e.g., SMB path, preview kind).
type EnricherPlugin interface {
	ID() string
	Order() int
	Enrich(ctx context.Context, hit *SearchHit)
}
