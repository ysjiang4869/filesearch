package common

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"path"
	"sort"
	"strings"
	"time"

	"filesearch/internal/plugin"
)

// HitID returns a deterministic short ID for a logical relative path.
func HitID(relPath string) string {
	sum := sha1.Sum([]byte(relPath))
	return hex.EncodeToString(sum[:8])
}

// PreviewKind classifies a file extension for the frontend preview drawer.
func PreviewKind(ext string) string {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "jpg", "jpeg", "png", "gif", "webp", "bmp", "svg":
		return "image"
	case "heic", "heif", "tif", "tiff", "nef", "cr2", "cr3", "arw", "dng":
		return "image_raw"
	case "pdf":
		return "pdf"
	case "md", "markdown":
		return "markdown"
	case "txt", "csv", "tsv", "json", "yaml", "yml", "toml", "ini", "conf", "log",
		"xml", "html", "css", "js", "ts", "vue", "go", "py", "sh", "sql":
		return "text"
	case "mp4", "mov", "webm", "m4v", "mkv", "avi":
		return "video"
	default:
		return "other"
	}
}

// MatchStage evaluates all compiled filters that support the given stage.
func MatchStage(ctx context.Context, cq *plugin.CompiledQuery, stage plugin.FilterStage, cand *plugin.Candidate) (bool, error) {
	for _, pf := range cq.Filters {
		if !hasStage(pf.Plugin.Stages(), stage) {
			continue
		}
		ok, err := pf.Plugin.Match(ctx, cand, pf.Value)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func hasStage(stages []plugin.FilterStage, target plugin.FilterStage) bool {
	for _, s := range stages {
		if s == target {
			return true
		}
	}
	return false
}

// HitFromCandidate constructs a base SearchHit from a scanned Candidate.
func HitFromCandidate(c *plugin.Candidate, source string) plugin.SearchHit {
	mt := time.Unix(c.Mtime, 0)
	return plugin.SearchHit{
		ID:               HitID(c.RelPath),
		RelPath:          c.RelPath,
		Name:             c.Name,
		Dir:              c.Dir,
		Ext:              c.Ext,
		Size:             c.Size,
		Mtime:            c.Mtime,
		DisplayTime:      mt.Format("2006-01-02 15:04"),
		DisplayTimeLabel: "修改时间",
		Sources:          []string{source},
		Score:            10,
		PreviewKind:      PreviewKind(c.Ext),
		Metadata:         map[string]any{},
	}
}

// ExtFromName extracts lowercase extension without leading dot.
func ExtFromName(name string) string {
	ext := strings.TrimPrefix(path.Ext(name), ".")
	return strings.ToLower(ext)
}

// SortHits sorts hits according to SortBy and SortOrder.
func SortHits(hits []plugin.SearchHit, sortBy, sortOrder string) {
	asc := strings.EqualFold(sortOrder, "asc")
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		var less bool
		switch sortBy {
		case "name":
			less = strings.ToLower(a.Name) < strings.ToLower(b.Name)
		case "size":
			less = a.Size < b.Size
		case "time", "mtime":
			if a.DisplayTime != b.DisplayTime {
				less = a.DisplayTime < b.DisplayTime
			} else {
				less = a.Mtime < b.Mtime
			}
		default: // relevance
			if a.Score != b.Score {
				less = a.Score < b.Score
			} else {
				less = a.Mtime < b.Mtime
			}
		}
		if asc {
			return less
		}
		return !less
	})
}

// OptionBool reads a boolean option from CompiledQuery.Options.
func OptionBool(opts map[string]any, key string, fallback bool) bool {
	if opts == nil {
		return fallback
	}
	if v, ok := opts[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return fallback
}

// OptionInt reads an integer option from CompiledQuery.Options.
func OptionInt(opts map[string]any, key string, fallback int) int {
	if opts == nil {
		return fallback
	}
	v, ok := opts[key]
	if !ok {
		return fallback
	}
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case int64:
		return int(x)
	default:
		return fallback
	}
}
