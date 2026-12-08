package filters

import (
	"context"
	"strings"

	"filesearch/internal/plugin"
)

// CategoryExtensions maps logical file category keys to lowercase extensions.
var CategoryExtensions = map[string]map[string]bool{
	"document": setOf("md", "txt", "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "epub", "csv", "rtf", "odt", "ods", "pages", "numbers", "key"),
	"image":    setOf("jpg", "jpeg", "png", "heic", "heif", "webp", "gif", "bmp", "tif", "tiff", "nef", "cr2", "cr3", "arw", "dng", "svg"),
	"video":    setOf("mp4", "mov", "mkv", "avi", "wmv", "flv", "webm", "m4v", "mts", "m2ts", "ts", "3gp"),
	"audio":    setOf("mp3", "flac", "wav", "m4a", "aac", "ogg", "opus", "wma", "ape", "dsf"),
	"archive":  setOf("zip", "tar", "gz", "tgz", "7z", "rar", "bz2", "xz"),
	"code":     setOf("go", "py", "js", "ts", "tsx", "jsx", "vue", "json", "yaml", "yml", "toml", "ini", "conf", "sh", "sql", "html", "css", "xml", "log"),
}

// CategoriesFilter matches files by high-level category groups.
type CategoriesFilter struct{}

func (f *CategoriesFilter) ID() string    { return "categories" }
func (f *CategoriesFilter) Label() string { return "文件类型" }
func (f *CategoriesFilter) Group() string { return "file" }
func (f *CategoriesFilter) Order() int    { return 10 }
func (f *CategoriesFilter) Stages() []plugin.FilterStage {
	return []plugin.FilterStage{plugin.StageCandidate}
}
func (f *CategoriesFilter) ApplicableProviders() []string {
	return []string{"filesystem", "doc_content", "unified"}
}
func (f *CategoriesFilter) HasDynamicOptions() bool { return false }
func (f *CategoriesFilter) DynamicOptions(context.Context) ([]plugin.OptionItem, error) {
	return nil, nil
}

func (f *CategoriesFilter) Schema() plugin.FieldSchema {
	return plugin.FieldSchema{
		Key:    f.ID(),
		Label:  f.Label(),
		Widget: "chips",
		Options: []plugin.OptionItem{
			{Value: "document", Label: "文档"},
			{Value: "image", Label: "图片"},
			{Value: "video", Label: "视频"},
			{Value: "audio", Label: "音频"},
			{Value: "archive", Label: "压缩包"},
			{Value: "code", Label: "文本/代码"},
		},
	}
}

func (f *CategoriesFilter) Parse(raw any) (any, error) {
	list := toStringSlice(raw)
	if len(list) == 0 {
		return nil, nil
	}
	allowed := make(map[string]bool)
	for _, cat := range list {
		if exts, ok := CategoryExtensions[strings.ToLower(cat)]; ok {
			for ext := range exts {
				allowed[ext] = true
			}
		}
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	return allowed, nil
}

func (f *CategoriesFilter) Match(_ context.Context, item *plugin.Candidate, parsed any) (bool, error) {
	allowed, ok := parsed.(map[string]bool)
	if !ok || len(allowed) == 0 {
		return true, nil
	}
	return allowed[strings.ToLower(item.Ext)], nil
}

func setOf(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, item := range items {
		m[item] = true
	}
	return m
}

func toStringSlice(raw any) []string {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		var out []string
		for _, s := range v {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case string:
		var out []string
		for _, part := range strings.Split(v, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
