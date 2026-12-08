package extractors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"filesearch/internal/config"
	"filesearch/internal/plugin"
)

// ExternalExtractor supports zero-recompile extension via external scripts or HTTP services
// (e.g., RapidOCR HTTP server, OFD invoice parser, custom binary extractors).
type ExternalExtractor struct {
	cfg    config.ExternalExtractorConfig
	extSet map[string]bool
	client *http.Client
}

func NewExternalExtractor(cfg config.ExternalExtractorConfig) *ExternalExtractor {
	set := make(map[string]bool, len(cfg.Extensions))
	for _, ext := range cfg.Extensions {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
		if clean != "" {
			set[clean] = true
		}
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &ExternalExtractor{
		cfg:    cfg,
		extSet: set,
		client: &http.Client{Timeout: timeout},
	}
}

func (e *ExternalExtractor) ID() string { return e.cfg.ID }
func (e *ExternalExtractor) Name() string {
	if e.cfg.Name != "" {
		return e.cfg.Name
	}
	return e.cfg.ID
}
func (e *ExternalExtractor) Priority() int {
	if e.cfg.Priority > 0 {
		return e.cfg.Priority
	}
	return 60
}
func (e *ExternalExtractor) NeedsOCR() bool       { return e.cfg.NeedsOCR }
func (e *ExternalExtractor) Extensions() []string { return e.cfg.Extensions }

func (e *ExternalExtractor) Available() bool {
	if e.cfg.Kind == "http" {
		return e.cfg.Endpoint != ""
	}
	if e.cfg.Command == "" {
		return false
	}
	if _, err := os.Stat(e.cfg.Command); err == nil {
		return true
	}
	_, err := exec.LookPath(e.cfg.Command)
	return err == nil
}

func (e *ExternalExtractor) CanHandle(ext string, opts plugin.ExtractOptions) bool {
	if e.cfg.NeedsOCR && !opts.EnableOCR {
		return false
	}
	if len(e.extSet) == 0 {
		return true
	}
	return e.extSet[strings.ToLower(ext)]
}

func (e *ExternalExtractor) Extract(ctx context.Context, absPath string, opts plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	if e.cfg.Kind == "http" {
		return e.extractHTTP(ctx, absPath, opts)
	}
	return e.extractScript(ctx, absPath, opts)
}

type externalResponse struct {
	Text      string         `json:"text"`
	PageCount int            `json:"page_count"`
	DocYear   *int           `json:"doc_year"`
	Metadata  map[string]any `json:"metadata"`
}

func (e *ExternalExtractor) extractScript(ctx context.Context, absPath string, opts plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	payload, _ := json.Marshal(map[string]any{
		"path":          absPath,
		"enable_ocr":    opts.EnableOCR,
		"ocr_max_pages": opts.OCRMaxPages,
	})
	timeout := time.Duration(e.cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, e.cfg.Command, e.cfg.Args...)
	cmd.Stdin = bytes.NewReader(payload)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	var resp externalResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		// Allow plain text stdout fallback for ultra-simple scripts.
		resp.Text = strings.TrimSpace(stdout.String())
		resp.PageCount = 1
	}
	kind := "text"
	if e.cfg.NeedsOCR {
		kind = "ocr"
	}
	return &plugin.ExtractedDoc{
		Text:        resp.Text,
		PageCount:   max(1, resp.PageCount),
		DocYear:     resp.DocYear,
		Metadata:    resp.Metadata,
		Engine:      e.cfg.ID,
		ExtractKind: kind,
	}, nil
}

func (e *ExternalExtractor) extractHTTP(ctx context.Context, absPath string, _ plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filepath.Base(absPath))
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(part, io.LimitReader(f, 32*1024*1024)); err != nil {
		return nil, err
	}
	_ = writer.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.Endpoint, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if e.cfg.AuthHeader != "" {
		req.Header.Set("Authorization", e.cfg.AuthHeader)
	}

	res, err := e.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, fmt.Errorf("external extractor %s returned status %d", e.cfg.ID, res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}

	var resp externalResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		resp.Text = strings.TrimSpace(string(raw))
		resp.PageCount = 1
	}
	kind := "text"
	if e.cfg.NeedsOCR {
		kind = "ocr"
	}
	return &plugin.ExtractedDoc{
		Text:        resp.Text,
		PageCount:   max(1, resp.PageCount),
		DocYear:     resp.DocYear,
		Metadata:    resp.Metadata,
		Engine:      e.cfg.ID,
		ExtractKind: kind,
	}, nil
}
