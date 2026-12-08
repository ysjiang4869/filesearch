package filters

import (
	"context"
	"strings"

	"filesearch/internal/plugin"
)

// ExtensionsFilter filters by custom file extensions (case-insensitive, without leading dot).
type ExtensionsFilter struct{}

func (f *ExtensionsFilter) ID() string    { return "extensions" }
func (f *ExtensionsFilter) Label() string { return "扩展名" }
func (f *ExtensionsFilter) Group() string { return "file" }
func (f *ExtensionsFilter) Order() int    { return 20 }
func (f *ExtensionsFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StageCandidate, plugin.StagePushdown}
}
func (f *ExtensionsFilter) ApplicableProviders() []string { return []string{"*"} }
func (f *ExtensionsFilter) HasDynamicOptions() bool       { return false }
func (f *ExtensionsFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}

func (f *ExtensionsFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Widget:      "tags",
		Placeholder: "输入后缀回车，如 pdf, docx, heic, nef",
	}
}

func (f *ExtensionsFilter) Parse(raw any) (any, error) {
	list := toStringSlice(raw)
	if len(list) == 0 {
		return nil, nil
	}
	set := make(map[string]bool, len(list))
	for _, ext := range list {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if clean != "" {
			set[clean] = true
		}
	}
	if len(set) == 0 {
		return nil, nil
	}
	return set, nil
}

func (f *ExtensionsFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	set, ok := parsed.(map[string]bool)
	if !ok || len(set) == 0 {
		return true, nil
	}
	return set[strings.ToLower(item.Ext)], nil
}

// BuildQuMagieSQL pushes extension filtering down to MariaDB cFileName LIKE '%.ext'.
func (f *ExtensionsFilter) BuildQuMagieSQL(parsed any, _ string) (*plugin.QuMagieSQLClause, error) {
	set, ok := parsed.(map[string]bool)
	if !ok || len(set) == 0 {
		return nil, nil
	}
	parts := make([]string, 0, len(set))
	args := make([]any, 0, len(set))
	for ext := range set {
		parts = append(parts, "LOWER(m.cFileName) LIKE ?")
		args = append(args, "%."+ext)
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: "(" + strings.Join(parts, " OR ") + ")",
		Args:     args,
	}, nil
}
