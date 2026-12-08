package extractors

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"filesearch/internal/plugin"
)

var ocrImageExts = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "webp": true, "bmp": true, "tif": true, "tiff": true,
}

// TesseractOCRExtractor performs on-demand OCR on images and scanned PDFs.
// It is never invoked unless ExtractOptions.EnableOCR is true.
type TesseractOCRExtractor struct {
	tesseractBin string
	pdftoppmBin  string
	lang         string
}

func NewTesseractOCRExtractor(lang string) *TesseractOCRExtractor {
	if strings.TrimSpace(lang) == "" {
		lang = "chi_sim+eng"
	}
	t, _ := exec.LookPath("tesseract")
	p, _ := exec.LookPath("pdftoppm")
	return &TesseractOCRExtractor{
		tesseractBin: t,
		pdftoppmBin:  p,
		lang:         lang,
	}
}

func (e *TesseractOCRExtractor) ID() string    { return "ocr_tesseract" }
func (e *TesseractOCRExtractor) Name() string  { return fmt.Sprintf("内置 OCR（Tesseract %s）", e.lang) }
func (e *TesseractOCRExtractor) Priority() int { return 50 } // Lower than text extractors; acts as OCR fallback
func (e *TesseractOCRExtractor) NeedsOCR() bool { return true }
func (e *TesseractOCRExtractor) Available() bool { return e.tesseractBin != "" }

func (e *TesseractOCRExtractor) Extensions() []string {
	if e.pdftoppmBin != "" {
		return []string{"pdf", "png", "jpg", "jpeg", "webp", "bmp", "tif", "tiff"}
	}
	return []string{"png", "jpg", "jpeg", "webp", "bmp", "tif", "tiff"}
}

func (e *TesseractOCRExtractor) CanHandle(ext string, opts plugin.ExtractOptions) bool {
	if !opts.EnableOCR {
		return false
	}
	ext = strings.ToLower(ext)
	if ocrImageExts[ext] {
		return true
	}
	return ext == "pdf" && e.pdftoppmBin != ""
}

func (e *TesseractOCRExtractor) Extract(ctx context.Context, absPath string, opts plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(absPath), "."))
	if ext == "pdf" {
		return e.extractPDF(ctx, absPath, opts.OCRMaxPages)
	}
	txt, err := e.runTesseract(ctx, absPath)
	if err != nil {
		return nil, err
	}
	return &plugin.ExtractedDoc{
		Text:        txt,
		PageCount:   1,
		Engine:      e.ID() + ":" + e.lang,
		ExtractKind: "ocr",
	}, nil
}

func (e *TesseractOCRExtractor) extractPDF(ctx context.Context, absPath string, maxPages int) (*plugin.ExtractedDoc, error) {
	if maxPages <= 0 {
		maxPages = 30
	}
	tmpDir, err := os.MkdirTemp("", "filesearch-ocr-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	prefix := filepath.Join(tmpDir, "page")
	cmd := exec.CommandContext(ctx, e.pdftoppmBin, "-png", "-r", "160", "-f", "1", "-l", strconv.Itoa(maxPages), absPath, prefix)
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	matches, err := filepath.Glob(prefix + "-*.png")
	if err != nil {
		return nil, err
	}
	sort.Strings(matches)

	pages := make([]string, 0, len(matches))
	for _, imgPath := range matches {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		txt, err := e.runTesseract(ctx, imgPath)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			pages = append(pages, "")
			continue
		}
		pages = append(pages, txt)
	}

	return &plugin.ExtractedDoc{
		Text:        strings.Join(pages, "\f"),
		PageCount:   len(pages),
		Engine:      e.ID() + ":" + e.lang,
		ExtractKind: "ocr",
	}, nil
}

func (e *TesseractOCRExtractor) runTesseract(ctx context.Context, imgPath string) (string, error) {
	cmd := exec.CommandContext(ctx, e.tesseractBin, imgPath, "stdout", "-l", e.lang, "--psm", "3")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(stdout.String()), nil
}
