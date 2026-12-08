package filters

import (
	"context"
	"strconv"
	"strings"

	"filesearch/internal/plugin"
)

// SizeRangeValue holds optional min/max file size bounds in bytes.
type SizeRangeValue struct {
	Min *int64
	Max *int64
}

// SizeRangeFilter filters files by byte size bounds.
type SizeRangeFilter struct{}

func (f *SizeRangeFilter) ID() string    { return "size_range" }
func (f *SizeRangeFilter) Label() string { return "文件大小" }
func (f *SizeRangeFilter) Group() string { return "file" }
func (f *SizeRangeFilter) Order() int    { return 40 }
func (f *SizeRangeFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StageCandidate, plugin.StagePushdown}
}
func (f *SizeRangeFilter) ApplicableProviders() []string { return []string{"*"} }
func (f *SizeRangeFilter) HasDynamicOptions() bool       { return false }
func (f *SizeRangeFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}

func (f *SizeRangeFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:    f.ID(),
		Label:  f.Label(),
		Widget: "size_range",
	}
}

func (f *SizeRangeFilter) Parse(raw any) (any, error) {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, nil
	}
	var val SizeRangeValue
	if minV, ok := parseInt64(m["min"]); ok && minV > 0 {
		val.Min = &minV
	}
	if maxV, ok := parseInt64(m["max"]); ok && maxV > 0 {
		val.Max = &maxV
	}
	if val.Min == nil && val.Max == nil {
		return nil, nil
	}
	return val, nil
}

func (f *SizeRangeFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	val, ok := parsed.(SizeRangeValue)
	if !ok {
		return true, nil
	}
	if val.Min != nil && item.Size < *val.Min {
		return false, nil
	}
	if val.Max != nil && item.Size > *val.Max {
		return false, nil
	}
	return true, nil
}

func (f *SizeRangeFilter) BuildQuMagieSQL(parsed any, _ string) (*plugin.QuMagieSQLClause, error) {
	val, ok := parsed.(SizeRangeValue)
	if !ok {
		return nil, nil
	}
	var parts []string
	var args []any
	if val.Min != nil {
		parts = append(parts, "m.iFileSize >= ?")
		args = append(args, *val.Min)
	}
	if val.Max != nil {
		parts = append(parts, "m.iFileSize <= ?")
		args = append(args, *val.Max)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: "(" + strings.Join(parts, " AND ") + ")",
		Args:     args,
	}, nil
}

func parseInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		return int64(x), true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}
