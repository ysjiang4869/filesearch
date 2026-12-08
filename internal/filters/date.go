package filters

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"filesearch/internal/plugin"
)

// YearFilter filters by quick year selection (mtime for files, shooting date for QuMagie).
type YearFilter struct{}

func (f *YearFilter) ID() string    { return "year" }
func (f *YearFilter) Label() string { return "年份" }
func (f *YearFilter) Group() string { return "file" }
func (f *YearFilter) Order() int    { return 30 }
func (f *YearFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StageCandidate, plugin.StagePushdown}
}
func (f *YearFilter) ApplicableProviders() []string { return []string{"*"} }
func (f *YearFilter) HasDynamicOptions() bool       { return false }
func (f *YearFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}

func (f *YearFilter) Schema() plugin.FieldSchema {
	nowYear := time.Now().Year()
	opts := make([]plugin.OptionItem, 0, 7)
	for y := nowYear; y >= nowYear-6; y-- {
		opts = append(opts, plugin.OptionItem{Value: y, Label: fmt.Sprintf("%d", y)})
	}
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Description: "文件按修改年份筛选；媒体模式按拍摄年份筛选",
		Widget:      "chips",
		Options:     opts,
	}
}

func (f *YearFilter) Parse(raw any) (any, error) {
	years := toIntSlice(raw)
	if len(years) == 0 {
		return nil, nil
	}
	set := make(map[int]bool, len(years))
	for _, y := range years {
		if y >= 1970 && y <= 2100 {
			set[y] = true
		}
	}
	if len(set) == 0 {
		return nil, nil
	}
	return set, nil
}

func (f *YearFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	set, ok := parsed.(map[int]bool)
	if !ok || len(set) == 0 {
		return true, nil
	}
	y := time.Unix(item.Mtime, 0).Year()
	return set[y], nil
}

func (f *YearFilter) BuildQuMagieSQL(parsed any, _ string) (*plugin.QuMagieSQLClause, error) {
	set, ok := parsed.(map[int]bool)
	if !ok || len(set) == 0 {
		return nil, nil
	}
	parts := make([]string, 0, len(set))
	args := make([]any, 0, len(set))
	for y := range set {
		parts = append(parts, "m.YearMonthDay LIKE ?")
		args = append(args, fmt.Sprintf("%04d-%%", y))
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: "(" + strings.Join(parts, " OR ") + ")",
		Args:     args,
	}, nil
}

// DateRangeValue holds parsed inclusive date bounds.
type DateRangeValue struct {
	From     *time.Time
	To       *time.Time
	FromDate string // YYYY-MM-DD
	ToDate   string // YYYY-MM-DD
}

// DateRangeFilter filters by inclusive start/end dates.
type DateRangeFilter struct{}

func (f *DateRangeFilter) ID() string    { return "date_range" }
func (f *DateRangeFilter) Label() string { return "日期区间" }
func (f *DateRangeFilter) Group() string { return "file" }
func (f *DateRangeFilter) Order() int    { return 35 }
func (f *DateRangeFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StageCandidate, plugin.StagePushdown}
}
func (f *DateRangeFilter) ApplicableProviders() []string { return []string{"*"} }
func (f *DateRangeFilter) HasDynamicOptions() bool       { return false }
func (f *DateRangeFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}

func (f *DateRangeFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:    f.ID(),
		Label:  f.Label(),
		Widget: "date_range",
	}
}

func (f *DateRangeFilter) Parse(raw any) (any, error) {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, nil
	}
	var val DateRangeValue
	if s, _ := m["from"].(string); strings.TrimSpace(s) != "" {
		t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), time.Local)
		if err != nil {
			return nil, fmt.Errorf("invalid date_range.from: %w", err)
		}
		val.From = &t
		val.FromDate = strings.TrimSpace(s)
	}
	if s, _ := m["to"].(string); strings.TrimSpace(s) != "" {
		t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), time.Local)
		if err != nil {
			return nil, fmt.Errorf("invalid date_range.to: %w", err)
		}
		endOfDay := t.Add(24*time.Hour - time.Nanosecond)
		val.To = &endOfDay
		val.ToDate = strings.TrimSpace(s)
	}
	if val.From == nil && val.To == nil {
		return nil, nil
	}
	return val, nil
}

func (f *DateRangeFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	val, ok := parsed.(DateRangeValue)
	if !ok {
		return true, nil
	}
	mt := time.Unix(item.Mtime, 0)
	if val.From != nil && mt.Before(*val.From) {
		return false, nil
	}
	if val.To != nil && mt.After(*val.To) {
		return false, nil
	}
	return true, nil
}

func (f *DateRangeFilter) BuildQuMagieSQL(parsed any, _ string) (*plugin.QuMagieSQLClause, error) {
	val, ok := parsed.(DateRangeValue)
	if !ok {
		return nil, nil
	}
	var parts []string
	var args []any
	if val.FromDate != "" {
		parts = append(parts, "m.YearMonthDay >= ?")
		args = append(args, val.FromDate)
	}
	if val.ToDate != "" {
		parts = append(parts, "m.YearMonthDay <= ?")
		args = append(args, val.ToDate)
	}
	if len(parts) == 0 {
		return nil, nil
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: "(" + strings.Join(parts, " AND ") + ")",
		Args:     args,
	}, nil
}

func toIntSlice(raw any) []int {
	if raw == nil {
		return nil
	}
	var out []int
	switch v := raw.(type) {
	case int:
		return []int{v}
	case float64:
		return []int{int(v)}
	case string:
		for _, part := range strings.Split(v, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
				out = append(out, n)
			}
		}
	case []int:
		return v
	case []any:
		for _, item := range v {
			switch x := item.(type) {
			case float64:
				out = append(out, int(x))
			case int:
				out = append(out, x)
			case string:
				if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
					out = append(out, n)
				}
			}
		}
	}
	return out
}
