package filters

import (
	"context"
	"fmt"
	"strings"

	"filesearch/internal/plugin"
)

// QuMagieFacetSource supplies dynamic filter options from QuMagie MariaDB s01.
type QuMagieFacetSource interface {
	ListFaces(ctx context.Context) ([]plugin.OptionItem, error)
	ListObjects(ctx context.Context) ([]plugin.OptionItem, error)
	ListCameras(ctx context.Context) ([]plugin.OptionItem, error)
}

// MediaTypesFilter selects picture and/or video records in QuMagie.
type MediaTypesFilter struct{}

func (f *MediaTypesFilter) ID() string    { return "media_types" }
func (f *MediaTypesFilter) Label() string { return "媒体类型" }
func (f *MediaTypesFilter) Group() string { return "media" }
func (f *MediaTypesFilter) Order() int    { return 100 }
func (f *MediaTypesFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePushdown}
}
func (f *MediaTypesFilter) ApplicableProviders() []string { return []string{"qumagie"} }
func (f *MediaTypesFilter) HasDynamicOptions() bool       { return false }
func (f *MediaTypesFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *MediaTypesFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:    f.ID(),
		Label:  f.Label(),
		Widget: "chips",
		Options: []plugin.OptionItem{
			{Value: "picture", Label: "图片"},
			{Value: "video", Label: "视频"},
		},
	}
}
func (f *MediaTypesFilter) Parse(raw any) (any, error) {
	list := toStringSlice(raw)
	if len(list) == 0 {
		return nil, nil
	}
	set := make(map[string]bool)
	for _, s := range list {
		s = strings.ToLower(s)
		if s == "picture" || s == "video" {
			set[s] = true
		}
	}
	if len(set) == 0 {
		return nil, nil
	}
	return set, nil
}
func (f *MediaTypesFilter) Match(_ context.Context, _ *plugin.Candidate, _ any) (bool, error) {
	return true, nil
}

// FacesFilterValue stores selected QuMagie Face GroupIds and OR/AND match mode.
type FacesFilterValue struct {
	IDs  []int
	Mode string // "any" (OR) | "all" (co-appearance AND)
}

// QuMagieFacesFilter filters photos/videos by QuMagie face groups.
type QuMagieFacesFilter struct {
	Source QuMagieFacetSource
}

func (f *QuMagieFacesFilter) ID() string    { return "qumagie_faces" }
func (f *QuMagieFacesFilter) Label() string { return "人物筛选" }
func (f *QuMagieFacesFilter) Group() string { return "media" }
func (f *QuMagieFacesFilter) Order() int    { return 110 }
func (f *QuMagieFacesFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePushdown}
}
func (f *QuMagieFacesFilter) ApplicableProviders() []string { return []string{"qumagie"} }
func (f *QuMagieFacesFilter) HasDynamicOptions() bool       { return true }
func (f *QuMagieFacesFilter) DynamicOptions(ctx context.Context) ([]plugin.OptionItem, error) {
	if f.Source == nil {
		return nil, nil
	}
	return f.Source.ListFaces(ctx)
}
func (f *QuMagieFacesFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Description: "支持包含任一人（OR）或同框出现（AND）",
		Widget:      "multi_select_mode",
		Placeholder: "选择人物...",
		Modes: []plugin.OptionItem{
			{Value: "any", Label: "包含任一人"},
			{Value: "all", Label: "同时出现（同框）"},
		},
	}
}
func (f *QuMagieFacesFilter) Parse(raw any) (any, error) {
	if raw == nil {
		return nil, nil
	}
	val := FacesFilterValue{Mode: "any"}
	switch v := raw.(type) {
	case map[string]any:
		val.IDs = toIntSlice(v["values"])
		if len(val.IDs) == 0 {
			val.IDs = toIntSlice(v["ids"])
		}
		if m, ok := v["mode"].(string); ok && strings.ToLower(m) == "all" {
			val.Mode = "all"
		}
	default:
		val.IDs = toIntSlice(raw)
	}
	if len(val.IDs) == 0 {
		return nil, nil
	}
	return val, nil
}
func (f *QuMagieFacesFilter) Match(_ context.Context, _ *plugin.Candidate, _ any) (bool, error) {
	return true, nil
}
func (f *QuMagieFacesFilter) BuildQuMagieSQL(parsed any, mediaType string) (*plugin.QuMagieSQLClause, error) {
	val, ok := parsed.(FacesFilterValue)
	if !ok || len(val.IDs) == 0 {
		return nil, nil
	}
	mt := 1
	idCol := "m.iPictureId"
	if mediaType == "video" {
		mt = 2
		idCol = "m.iVideoId"
	}
	placeholders := make([]string, len(val.IDs))
	args := make([]any, 0, len(val.IDs)+2)
	args = append(args, mt)
	for i, id := range val.IDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	inSQL := strings.Join(placeholders, ",")
	if val.Mode == "all" && len(val.IDs) > 1 {
		args = append(args, len(val.IDs))
		return &plugin.QuMagieSQLClause{
			WhereSQL: fmt.Sprintf("%s IN (SELECT mf.MediaId FROM mediaFaceTable mf WHERE mf.MediaType = ? AND mf.GroupId IN (%s) GROUP BY mf.MediaId HAVING COUNT(DISTINCT mf.GroupId) = ?)", idCol, inSQL),
			Args:     args,
		}, nil
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: fmt.Sprintf("%s IN (SELECT DISTINCT mf.MediaId FROM mediaFaceTable mf WHERE mf.MediaType = ? AND mf.GroupId IN (%s))", idCol, inSQL),
		Args:     args,
	}, nil
}

// QuMagieObjectsFilter filters pictures by QuMagie 420-class AI object labels.
type QuMagieObjectsFilter struct {
	Source QuMagieFacetSource
}

func (f *QuMagieObjectsFilter) ID() string    { return "qumagie_objects" }
func (f *QuMagieObjectsFilter) Label() string { return "AI 物体/场景标签" }
func (f *QuMagieObjectsFilter) Group() string { return "media" }
func (f *QuMagieObjectsFilter) Order() int    { return 120 }
func (f *QuMagieObjectsFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePushdown}
}
func (f *QuMagieObjectsFilter) ApplicableProviders() []string { return []string{"qumagie"} }
func (f *QuMagieObjectsFilter) HasDynamicOptions() bool       { return true }
func (f *QuMagieObjectsFilter) DynamicOptions(ctx context.Context) ([]plugin.OptionItem, error) {
	if f.Source == nil {
		return nil, nil
	}
	return f.Source.ListObjects(ctx)
}
func (f *QuMagieObjectsFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Description: "复用 QuMagie 已识别的 420 类物体/场景标签（仅图片）",
		Widget:      "multi_select",
		Placeholder: "选择标签，如 截屏、名片、植物...",
	}
}
func (f *QuMagieObjectsFilter) Parse(raw any) (any, error) {
	ids := toIntSlice(raw)
	if len(ids) == 0 {
		return nil, nil
	}
	return ids, nil
}
func (f *QuMagieObjectsFilter) Match(_ context.Context, _ *plugin.Candidate, _ any) (bool, error) {
	return true, nil
}
func (f *QuMagieObjectsFilter) BuildQuMagieSQL(parsed any, mediaType string) (*plugin.QuMagieSQLClause, error) {
	ids, ok := parsed.([]int)
	if !ok || len(ids) == 0 {
		return nil, nil
	}
	if mediaType == "video" {
		// Object tags are picture-only; exclude videos when object tags are requested.
		return &plugin.QuMagieSQLClause{WhereSQL: "1 = 0"}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: fmt.Sprintf("m.iPictureId IN (SELECT DISTINCT oc.iPictureId FROM pictureImgClassMapping oc WHERE oc.ImgClass IN (%s))", strings.Join(placeholders, ",")),
		Args:     args,
	}, nil
}

// QuMagieCameraFilter filters photos by camera Model.
type QuMagieCameraFilter struct {
	Source QuMagieFacetSource
}

func (f *QuMagieCameraFilter) ID() string    { return "qumagie_camera" }
func (f *QuMagieCameraFilter) Label() string { return "拍摄设备" }
func (f *QuMagieCameraFilter) Group() string { return "media" }
func (f *QuMagieCameraFilter) Order() int    { return 130 }
func (f *QuMagieCameraFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePushdown}
}
func (f *QuMagieCameraFilter) ApplicableProviders() []string { return []string{"qumagie"} }
func (f *QuMagieCameraFilter) HasDynamicOptions() bool       { return true }
func (f *QuMagieCameraFilter) DynamicOptions(ctx context.Context) ([]plugin.OptionItem, error) {
	if f.Source == nil {
		return nil, nil
	}
	return f.Source.ListCameras(ctx)
}
func (f *QuMagieCameraFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Widget:      "select",
		Placeholder: "全部设备",
	}
}
func (f *QuMagieCameraFilter) Parse(raw any) (any, error) {
	s, ok := raw.(string)
	if !ok {
		return nil, nil
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	return s, nil
}
func (f *QuMagieCameraFilter) Match(_ context.Context, _ *plugin.Candidate, _ any) (bool, error) {
	return true, nil
}
func (f *QuMagieCameraFilter) BuildQuMagieSQL(parsed any, mediaType string) (*plugin.QuMagieSQLClause, error) {
	model, ok := parsed.(string)
	if !ok || model == "" {
		return nil, nil
	}
	if mediaType == "video" {
		return &plugin.QuMagieSQLClause{WhereSQL: "1 = 0"}, nil
	}
	return &plugin.QuMagieSQLClause{
		WhereSQL: "m.Model = ?",
		Args:     []any{model},
	}, nil
}

// QuMagieFavoriteFilter filters only favorited photos/videos.
type QuMagieFavoriteFilter struct{}

func (f *QuMagieFavoriteFilter) ID() string    { return "qumagie_favorite" }
func (f *QuMagieFavoriteFilter) Label() string { return "仅看收藏" }
func (f *QuMagieFavoriteFilter) Group() string { return "media" }
func (f *QuMagieFavoriteFilter) Order() int    { return 140 }
func (f *QuMagieFavoriteFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePushdown}
}
func (f *QuMagieFavoriteFilter) ApplicableProviders() []string { return []string{"qumagie"} }
func (f *QuMagieFavoriteFilter) HasDynamicOptions() bool       { return false }
func (f *QuMagieFavoriteFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *QuMagieFavoriteFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:    f.ID(),
		Label:  f.Label(),
		Widget: "toggle",
	}
}
func (f *QuMagieFavoriteFilter) Parse(raw any) (any, error) {
	b, ok := raw.(bool)
	if !ok || !b {
		return nil, nil
	}
	return true, nil
}
func (f *QuMagieFavoriteFilter) Match(_ context.Context, _ *plugin.Candidate, _ any) (bool, error) {
	return true, nil
}
func (f *QuMagieFavoriteFilter) BuildQuMagieSQL(parsed any, _ string) (*plugin.QuMagieSQLClause, error) {
	if b, ok := parsed.(bool); ok && b {
		return &plugin.QuMagieSQLClause{WhereSQL: "m.iLike > 0"}, nil
	}
	return nil, nil
}

// QuMagieOCROnlyFilter restricts QuMagie search to images with OCR text matches.
type QuMagieOCROnlyFilter struct{}

func (f *QuMagieOCROnlyFilter) ID() string    { return "qumagie_ocr_only" }
func (f *QuMagieOCROnlyFilter) Label() string { return "仅搜图片 OCR 文字" }
func (f *QuMagieOCROnlyFilter) Group() string { return "media" }
func (f *QuMagieOCROnlyFilter) Order() int    { return 150 }
func (f *QuMagieOCROnlyFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StagePushdown}
}
func (f *QuMagieOCROnlyFilter) ApplicableProviders() []string { return []string{"qumagie"} }
func (f *QuMagieOCROnlyFilter) HasDynamicOptions() bool       { return false }
func (f *QuMagieOCROnlyFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}
func (f *QuMagieOCROnlyFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:         f.ID(),
		Label:       f.Label(),
		Description: "仅返回在 QuMagie pictureOcr（22万+条）中识别到文字的图片",
		Widget:      "toggle",
	}
}
func (f *QuMagieOCROnlyFilter) Parse(raw any) (any, error) {
	b, ok := raw.(bool)
	if !ok || !b {
		return nil, nil
	}
	return true, nil
}
func (f *QuMagieOCROnlyFilter) Match(_ context.Context, _ *plugin.Candidate, _ any) (bool, error) {
	return true, nil
}
func (f *QuMagieOCROnlyFilter) BuildQuMagieSQL(parsed any, mediaType string) (*plugin.QuMagieSQLClause, error) {
	if b, ok := parsed.(bool); ok && b {
		if mediaType == "video" {
			return &plugin.QuMagieSQLClause{WhereSQL: "1 = 0"}, nil
		}
		return &plugin.QuMagieSQLClause{
			WhereSQL: "EXISTS (SELECT 1 FROM pictureOcr o WHERE o.iPictureId = m.iPictureId)",
		}, nil
	}
	return nil, nil
}
