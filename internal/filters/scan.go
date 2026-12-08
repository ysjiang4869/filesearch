package filters

import (
	"context"
	"strings"
	"time"

	"filesearch/internal/plugin"
)

// ExcludeDirsFilter excludes matching subdirectory names during filesystem traversal.
type ExcludeDirsFilter struct{}

func (f *ExcludeDirsFilter) ID() string    { return "exclude_dirs" }
func (f *ExcludeDirsFilter) Label() string { return "排除子目录" }
func (f *ExcludeDirsFilter) Group() string { return "file" }
func (f *ExcludeDirsFilter) Order() int    { return 50 }
func (f *ExcludeDirsFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePreScan, plugin.StageCandidate}
}
func (f *ExcludeDirsFilter) ApplicableProviders() []string {
	return []string{"filesystem", "doc_content", "unified"}
}
func (f *ExcludeDirsFilter) HasDynamicOptions() bool { return false }
func (f *ExcludeDirsFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *ExcludeDirsFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Widget:      "tags",
		Placeholder: "输入要跳过的目录名，如 临时, 旧版",
	}
}
func (f *ExcludeDirsFilter) Parse(raw any) (any, error) {
	list := toStringSlice(raw)
	if len(list) == 0 {
		return nil, nil
	}
	set := make(map[string]bool, len(list))
	for _, s := range list {
		set[strings.ToLower(s)] = true
	}
	return set, nil
}
func (f *ExcludeDirsFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	excluded, _ := parsed.(map[string]bool)
	for _, name := range strings.Split(strings.Trim(item.Dir, "/"), "/") {
		if excluded[strings.ToLower(name)] {
			return false, nil
		}
	}
	return true, nil
}

// MaxDepthFilter limits directory recursion depth (0 = unlimited, 1 = current folder only).
type MaxDepthFilter struct{}

func (f *MaxDepthFilter) ID() string    { return "max_depth" }
func (f *MaxDepthFilter) Label() string { return "最大目录深度" }
func (f *MaxDepthFilter) Group() string { return "file" }
func (f *MaxDepthFilter) Order() int    { return 55 }
func (f *MaxDepthFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePreScan, plugin.StageCandidate}
}
func (f *MaxDepthFilter) ApplicableProviders() []string {
	return []string{"filesystem", "doc_content"}
}
func (f *MaxDepthFilter) HasDynamicOptions() bool { return false }
func (f *MaxDepthFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *MaxDepthFilter) Schema() plugin.FieldSchema {
	min := 0.0
	max := 20.0
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Description: "0 表示不限层数；1 表示仅搜索选中目录当前层",
		Widget:      "number",
		Placeholder: "0（不限）",
		Min:         &min,
		Max:         &max,
	}
}
func (f *MaxDepthFilter) Parse(raw any) (any, error) {
	n, ok := parseInt64(raw)
	if !ok || n <= 0 {
		return nil, nil
	}
	return int(n), nil
}
func (f *MaxDepthFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	maxDepth, ok := parsed.(int)
	if !ok || maxDepth <= 0 {
		return true, nil
	}
	return item.Depth <= maxDepth, nil
}

// DocYearRange holds optional document internal creation year bounds.
type DocYearRange struct {
	Min *int
	Max *int
}

// DocYearFilter filters documents by embedded PDF/Office creation year after extraction.
type DocYearFilter struct{}

func (f *DocYearFilter) ID() string    { return "doc_year" }
func (f *DocYearFilter) Label() string { return "文档内部年份" }
func (f *DocYearFilter) Group() string { return "content" }
func (f *DocYearFilter) Order() int    { return 60 }
func (f *DocYearFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePostExtract}
}
func (f *DocYearFilter) ApplicableProviders() []string { return []string{"doc_content"} }
func (f *DocYearFilter) HasDynamicOptions() bool       { return false }
func (f *DocYearFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *DocYearFilter) Schema() plugin.FieldSchema {
	min := 1990.0
	max := 2100.0
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Description: "优先读取 PDF/Office 内嵌创建年份，无内嵌属性时回退到修改年份",
		Widget:      "number_range",
		Placeholder: "如 2023 ~ 2026",
		Min:         &min,
		Max:         &max,
	}
}
func (f *DocYearFilter) Parse(raw any) (any, error) {
	m, ok := raw.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, nil
	}
	var val DocYearRange
	if v, ok := parseInt64(m["min"]); ok && v >= 1970 {
		n := int(v)
		val.Min = &n
	}
	if v, ok := parseInt64(m["max"]); ok && v >= 1970 {
		n := int(v)
		val.Max = &n
	}
	if val.Min == nil && val.Max == nil {
		return nil, nil
	}
	return val, nil
}
func (f *DocYearFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	val, ok := parsed.(DocYearRange)
	if !ok {
		return true, nil
	}
	var year int
	if item.Extracted != nil && item.Extracted.DocYear != nil {
		year = *item.Extracted.DocYear
	} else {
		// Fallback to mtime year if document has no embedded metadata year.
		year = unixYear(item.Mtime)
	}
	if val.Min != nil && year < *val.Min {
		return false, nil
	}
	if val.Max != nil && year > *val.Max {
		return false, nil
	}
	return true, nil
}

func unixYear(ts int64) int {
	if ts <= 0 {
		return 0
	}
	return time.Unix(ts, 0).Year()
}
