package extractors

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"filesearch/internal/plugin"
)

var officeExts = map[string]bool{
	"docx": true, "xlsx": true, "pptx": true, "epub": true, "odt": true, "ods": true,
}

var yearRegex = regexp.MustCompile(`\b(19\d{2}|20\d{2}|2100)\b`)

// OfficeXMLExtractor extracts text and embedded creation year from OOXML/EPUB/ODF files in pure Go.
type OfficeXMLExtractor struct{}

func (e *OfficeXMLExtractor) ID() string   { return "office_xml" }
func (e *OfficeXMLExtractor) Name() string { return "Office / EPUB（纯 Go 解析）" }
func (e *OfficeXMLExtractor) Priority() int { return 95 }
func (e *OfficeXMLExtractor) NeedsOCR() bool { return false }
func (e *OfficeXMLExtractor) Available() bool { return true }
func (e *OfficeXMLExtractor) Extensions() []string {
	return []string{"docx", "xlsx", "pptx", "epub", "odt", "ods"}
}
func (e *OfficeXMLExtractor) CanHandle(ext string, _ plugin.ExtractOptions) bool {
	return officeExts[strings.ToLower(ext)]
}

func (e *OfficeXMLExtractor) Extract(ctx context.Context, absPath string, _ plugin.ExtractOptions) (*plugin.ExtractedDoc, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	fi, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	// Safety cap: skip >100 MB office archives.
	if fi.Size() > 100*1024*1024 {
		return &plugin.ExtractedDoc{Engine: e.ID(), ExtractKind: "text"}, nil
	}

	zr, err := zip.OpenReader(absPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	var (
		parts   []string
		docYear *int
		pages   int
	)

	// Sort zip entries for deterministic slide/chapter ordering.
	files := append([]*zip.File(nil), zr.File...)
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })

	for _, f := range files {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		name := strings.ToLower(f.Name)
		if name == "docprops/core.xml" || name == "meta.xml" {
			if y := extractYearFromCoreXML(f); y != nil {
				docYear = y
			}
			continue
		}

		if !shouldReadZipEntry(name) {
			continue
		}
		txt, err := extractTextFromXMLZipEntry(f)
		if err != nil || strings.TrimSpace(txt) == "" {
			continue
		}
		parts = append(parts, txt)
		pages++
	}

	sep := "\n"
	if strings.HasSuffix(strings.ToLower(absPath), ".pptx") && len(parts) > 1 {
		sep = "\f"
	}
	if pages == 0 && len(parts) > 0 {
		pages = 1
	}

	return &plugin.ExtractedDoc{
		Text:        strings.Join(parts, sep),
		PageCount:   pages,
		DocYear:     docYear,
		Engine:      e.ID(),
		ExtractKind: "text",
	}, nil
}

func shouldReadZipEntry(name string) bool {
	switch {
	case name == "word/document.xml" || strings.HasPrefix(name, "word/header") || strings.HasPrefix(name, "word/footer"):
		return strings.HasSuffix(name, ".xml")
	case name == "xl/sharedstrings.xml" || strings.HasPrefix(name, "xl/worksheets/sheet"):
		return strings.HasSuffix(name, ".xml")
	case strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml"):
		return true
	case name == "content.xml": // ODT/ODS
		return true
	case strings.HasSuffix(name, ".xhtml") || strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".htm"):
		return true // EPUB chapters
	default:
		return false
	}
}

func extractTextFromXMLZipEntry(f *zip.File) (string, error) {
	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	dec := xml.NewDecoder(io.LimitReader(rc, 16*1024*1024))
	var b strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Best-effort partial text on malformed HTML/XML inside EPUB.
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch strings.ToLower(t.Name.Local) {
			case "p", "br", "tr", "row", "div", "li", "h1", "h2", "h3", "h4":
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
			case "tc", "td", "c", "tab":
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
			}
		case xml.CharData:
			s := strings.TrimSpace(string(t))
			if s != "" {
				b.WriteString(s)
			}
		}
	}
	return strings.TrimSpace(b.String()), nil
}

func extractYearFromCoreXML(f *zip.File) *int {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, 64*1024))
	if err != nil {
		return nil
	}
	// Prefer dcterms:created or creation-date over modified.
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	var inCreated, inModified bool
	var createdYear, modifiedYear *int
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			inCreated = local == "created" || local == "creation-date"
			inModified = local == "modified" || local == "date"
		case xml.EndElement:
			inCreated = false
			inModified = false
		case xml.CharData:
			if inCreated || inModified {
				if m := yearRegex.FindString(string(t)); m != "" {
					if y, err := strconv.Atoi(m); err == nil {
						if inCreated && createdYear == nil {
							createdYear = &y
						} else if inModified && modifiedYear == nil {
							modifiedYear = &y
						}
					}
				}
			}
		}
	}
	if createdYear != nil {
		return createdYear
	}
	return modifiedYear
}
