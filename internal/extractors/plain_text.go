package extractors

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"filesearch/internal/plugin"
)

const maxPlainTextBytes = 8 * 1024 * 1024 // 8 MiB safety cap

var plainTextExts = map[string]bool{
	"md": true, "markdown": true, "txt": true, "csv": true, "tsv": true,
	"json": true, "yaml": true, "yml": true, "toml": true, "ini": true,
	"conf": true, "cfg": true, "log": true, "xml": true, "html": true,
	"htm": true, "css": true, "js": true, "ts": true, "tsx": true,
	"jsx": true, "vue": true, "go": true, "py": true, "sh": true,
	"bash": true, "zsh": true, "sql": true, "java": true, "c": true,
	"h": true, "cpp": true, "rs": true, "rb": true, "php": true,
	"org": true, "rst": true, "tex": true, "srt": true, "ass": true,
}

// PlainTextExtractor reads UTF-8 text, Markdown, and source files natively in Go.
type PlainTextExtractor struct{}

func (e *PlainTextExtractor) ID() string   { return "plain_text" }
func (e *PlainTextExtractor) Name() string { return "纯文本 / Markdown / 代码" }
func (e *PlainTextExtractor) Priority() int { return 100 }
func (e *PlainTextExtractor) NeedsOCR() bool { return false }
func (e *PlainTextExtractor) Available() bool { return true }

func (e *PlainTextExtractor) Extensions() []string {
	return []string{"md", "txt", "csv", "json", "yaml", "yml", "log", "html", "xml", "go", "py", "js", "ts", "sql", "sh"}
}

func (e *PlainTextExtractor) CanHandle(ext string, _ plugin.ExtractOptions) bool {
	return plainTextExts[strings.ToLower(ext)]
}

func (e *PlainTextExtractor) Extract(ctx context.Context, absPath string, _ plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxPlainTextBytes))
	if err != nil {
		return nil, err
	}
	// Skip obvious binary files containing NUL bytes.
	if bytes.IndexByte(data, 0) >= 0 {
		return &plugin.ExtractedDoc{
			Engine:      e.ID(),
			ExtractKind: "text",
		}, nil
	}
	// Strip UTF-8 BOM if present.
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	text := string(data)
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, " ")
	}
	return &plugin.ExtractedDoc{
		Text:        text,
		PageCount:   1,
		Engine:      e.ID(),
		ExtractKind: "text",
	}, nil
}
