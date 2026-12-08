package extractors

import (
	"bytes"
	"context"
	"os/exec"
	"strings"

	"filesearch/internal/plugin"
)

// LegacyDocExtractor extracts text from legacy binary .doc files via catdoc or antiword.
type LegacyDocExtractor struct {
	binPath string
	binName string
}

func NewLegacyDocExtractor() *LegacyDocExtractor {
	if p, err := exec.LookPath("antiword"); err == nil {
		return &LegacyDocExtractor{binPath: p, binName: "antiword"}
	}
	if p, err := exec.LookPath("catdoc"); err == nil {
		return &LegacyDocExtractor{binPath: p, binName: "catdoc"}
	}
	return &LegacyDocExtractor{}
}

func (e *LegacyDocExtractor) ID() string          { return "legacy_doc" }
func (e *LegacyDocExtractor) Name() string        { return "旧版 Word (.doc)" }
func (e *LegacyDocExtractor) Priority() int       { return 85 }
func (e *LegacyDocExtractor) NeedsOCR() bool      { return false }
func (e *LegacyDocExtractor) Extensions() []string { return []string{"doc"} }
func (e *LegacyDocExtractor) Available() bool     { return e.binPath != "" }

func (e *LegacyDocExtractor) CanHandle(ext string, _ plugin.ExtractOptions) bool {
	return strings.EqualFold(ext, "doc")
}

func (e *LegacyDocExtractor) Extract(ctx context.Context, absPath string, _ plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	var args []string
	if e.binName == "antiword" {
		args = []string{"-m", "UTF-8.txt", absPath}
	} else {
		args = []string{"-w", absPath}
	}
	cmd := exec.CommandContext(ctx, e.binPath, args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return &plugin.ExtractedDoc{
		Text:        stdout.String(),
		PageCount:   1,
		Engine:      e.ID() + ":" + e.binName,
		ExtractKind: "text",
	}, nil
}
