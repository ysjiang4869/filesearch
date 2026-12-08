package extractors

import (
	"bytes"
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"filesearch/internal/plugin"
)

var pdfMetaYearRe = regexp.MustCompile(`(?m)^(?:CreationDate|ModDate):\s*.*?\b(19\d{2}|20\d{2}|2100)\b`)
var pdfPagesRe = regexp.MustCompile(`(?m)^Pages:\s*(\d+)`)

// PDFTextExtractor extracts embedded text layers and metadata from PDF files using poppler-utils.
type PDFTextExtractor struct {
	pdftotextBin string
	pdfinfoBin   string
}

func NewPDFTextExtractor() *PDFTextExtractor {
	t, _ := exec.LookPath("pdftotext")
	i, _ := exec.LookPath("pdfinfo")
	return &PDFTextExtractor{
		pdftotextBin: t,
		pdfinfoBin:   i,
	}
}

func (e *PDFTextExtractor) ID() string          { return "pdf_text" }
func (e *PDFTextExtractor) Name() string        { return "PDF 文本层（pdftotext）" }
func (e *PDFTextExtractor) Priority() int       { return 90 }
func (e *PDFTextExtractor) NeedsOCR() bool      { return false }
func (e *PDFTextExtractor) Extensions() []string { return []string{"pdf"} }
func (e *PDFTextExtractor) Available() bool     { return e.pdftotextBin != "" }

func (e *PDFTextExtractor) CanHandle(ext string, _ plugin.ExtractOptions) bool {
	return strings.EqualFold(ext, "pdf")
}

func (e *PDFTextExtractor) Extract(ctx context.Context, absPath string, _ plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	cmd := exec.CommandContext(ctx, e.pdftotextBin, "-enc", "UTF-8", absPath, "-")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	text := stdout.String()
	pages := strings.Count(text, "\f")
	if pages == 0 && strings.TrimSpace(text) != "" {
		pages = 1
	}

	var docYear *int
	if e.pdfinfoBin != "" {
		infoCmd := exec.CommandContext(ctx, e.pdfinfoBin, absPath)
		if out, err := infoCmd.Output(); err == nil {
			infoStr := string(out)
			if m := pdfMetaYearRe.FindStringSubmatch(infoStr); len(m) == 2 {
				if y, err := strconv.Atoi(m[1]); err == nil {
					docYear = &y
				}
			}
			if m := pdfPagesRe.FindStringSubmatch(infoStr); len(m) == 2 {
				if p, err := strconv.Atoi(m[1]); err == nil && p > 0 {
					pages = p
				}
			}
		}
	}

	return &plugin.ExtractedDoc{
		Text:        text,
		PageCount:   pages,
		DocYear:     docYear,
		Engine:      e.ID(),
		ExtractKind: "text",
	}, nil
}
