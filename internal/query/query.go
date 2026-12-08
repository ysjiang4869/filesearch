package query

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Snippet represents one matched text fragment with highlight rune spans.
type Snippet struct {
	Source     string   `json:"source"`
	Location   string   `json:"location,omitempty"`
	Text       string   `json:"text"`
	Highlights [][2]int `json:"highlights,omitempty"` // [startRune, endRune]
}

// Expr is a compiled search query supporting AND, OR, -NOT, "phrase", and regex.
type Expr struct {
	Raw           string
	RegexMode     bool
	CaseSensitive bool
	// Disjunctive clauses: at least one clause must match (unless empty -> match all).
	// Within a clause, every term must match (AND).
	OrClauses [][]string
	// Excluded terms: none may match.
	Excludes []string
	// Compiled regex when RegexMode is true.
	re *regexp.Regexp
}

// Empty reports whether no positive or negative keyword was provided.
func (e *Expr) Empty() bool {
	if e == nil {
		return true
	}
	if e.RegexMode {
		return e.re == nil
	}
	return len(e.OrClauses) == 0 && len(e.Excludes) == 0
}

// PositiveTerms returns flattened unique positive terms (useful for SQL pre-filtering or highlighting).
func (e *Expr) PositiveTerms() []string {
	if e == nil || e.RegexMode {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, clause := range e.OrClauses {
		for _, term := range clause {
			if !seen[term] {
				seen[term] = true
				out = append(out, term)
			}
		}
	}
	return out
}

// Parse compiles a user query string into an Expr.
// Syntax:
//   - space separates AND terms: `体检 2025`
//   - `|` or `OR` separates OR groups: `合同 | 协议`
//   - `-term` excludes matches containing term: `发票 -作废`
//   - `"exact phrase"` keeps spaces inside a single term
//   - regexMode compiles raw directly as Go regexp
func Parse(raw string, regexMode, caseSensitive bool) (*Expr, error) {
	trimmed := strings.TrimSpace(raw)
	expr := &Expr{
		Raw:           trimmed,
		RegexMode:     regexMode,
		CaseSensitive: caseSensitive,
	}
	if trimmed == "" {
		return expr, nil
	}

	if regexMode {
		pat := trimmed
		if !caseSensitive {
			pat = "(?i)" + pat
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %w", err)
		}
		expr.re = re
		return expr, nil
	}

	tokens := tokenize(trimmed)
	var currentClause []string
	flushClause := func() {
		if len(currentClause) > 0 {
			expr.OrClauses = append(expr.OrClauses, currentClause)
			currentClause = nil
		}
	}

	for _, tok := range tokens {
		if tok.isOpOr {
			flushClause()
			continue
		}
		val := tok.val
		if !caseSensitive {
			val = strings.ToLower(val)
		}
		if val == "" {
			continue
		}
		if tok.negated {
			expr.Excludes = append(expr.Excludes, val)
		} else {
			currentClause = append(currentClause, val)
		}
	}
	flushClause()

	return expr, nil
}

// Match reports whether text satisfies the compiled query.
func (e *Expr) Match(text string) bool {
	if e == nil || e.Empty() {
		return true
	}
	if e.RegexMode {
		return e.re.MatchString(text)
	}

	haystack := text
	if !e.CaseSensitive {
		haystack = strings.ToLower(text)
	}

	for _, ex := range e.Excludes {
		if strings.Contains(haystack, ex) {
			return false
		}
	}

	if len(e.OrClauses) == 0 {
		return true
	}

	for _, clause := range e.OrClauses {
		allMatch := true
		for _, term := range clause {
			if !strings.Contains(haystack, term) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

// ExtractSnippets locates up to maxSnippets context fragments with rune highlight indices.
// Pages separated by '\f' produce page-numbered locations ("第 N 页"); otherwise line numbers ("第 N 行").
func (e *Expr) ExtractSnippets(text, source string, maxSnippets int) []Snippet {
	if e == nil || e.Empty() || text == "" || maxSnippets <= 0 {
		return nil
	}
	if !e.Match(text) {
		return nil
	}

	hasPages := strings.ContainsRune(text, '\f')
	var snippets []Snippet

	if hasPages {
		pages := strings.Split(text, "\f")
		for idx, pageText := range pages {
			if len(snippets) >= maxSnippets {
				break
			}
			snips := e.findInChunk(pageText, source, fmt.Sprintf("第 %d 页", idx+1), maxSnippets-len(snippets))
			snippets = append(snippets, snips...)
		}
		return snippets
	}

	lines := strings.Split(text, "\n")
	for idx, line := range lines {
		if len(snippets) >= maxSnippets {
			break
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		snips := e.findInChunk(line, source, fmt.Sprintf("第 %d 行", idx+1), maxSnippets-len(snippets))
		snippets = append(snippets, snips...)
	}
	return snippets
}

// FindHighlightSpans computes rune-offset highlight ranges inside a short text string.
func (e *Expr) FindHighlightSpans(text string) [][2]int {
	if e == nil || e.Empty() || text == "" {
		return nil
	}
	var byteRanges [][2]int
	if e.RegexMode && e.re != nil {
		locs := e.re.FindAllStringIndex(text, 8)
		for _, loc := range locs {
			byteRanges = append(byteRanges, [2]int{loc[0], loc[1]})
		}
	} else {
		haystack := text
		if !e.CaseSensitive {
			haystack = strings.ToLower(text)
		}
		for _, term := range e.PositiveTerms() {
			if term == "" {
				continue
			}
			offset := 0
			for offset < len(haystack) {
				idx := strings.Index(haystack[offset:], term)
				if idx < 0 {
					break
				}
				start := offset + idx
				end := start + len(term)
				byteRanges = append(byteRanges, [2]int{start, end})
				offset = end
				if len(byteRanges) >= 12 {
					break
				}
			}
		}
	}
	if len(byteRanges) == 0 {
		return nil
	}

	// Convert byte indices to rune indices safely.
	spans := make([][2]int, 0, len(byteRanges))
	for _, br := range byteRanges {
		if br[0] < 0 || br[1] > len(text) || br[0] >= br[1] {
			continue
		}
		rStart := utf8.RuneCountInString(text[:br[0]])
		rEnd := rStart + utf8.RuneCountInString(text[br[0]:br[1]])
		spans = append(spans, [2]int{rStart, rEnd})
	}
	return mergeSpans(spans)
}

func (e *Expr) findInChunk(chunk, source, location string, limit int) []Snippet {
	if limit <= 0 || strings.TrimSpace(chunk) == "" {
		return nil
	}
	var firstMatchByte int = -1
	if e.RegexMode && e.re != nil {
		loc := e.re.FindStringIndex(chunk)
		if loc == nil {
			return nil
		}
		firstMatchByte = loc[0]
	} else {
		hay := chunk
		if !e.CaseSensitive {
			hay = strings.ToLower(chunk)
		}
		for _, term := range e.PositiveTerms() {
			if idx := strings.Index(hay, term); idx >= 0 {
				if firstMatchByte < 0 || idx < firstMatchByte {
					firstMatchByte = idx
				}
			}
		}
		if firstMatchByte < 0 {
			return nil
		}
	}

	// Build a clean window around the match in runes.
	cleanChunk := collapseSpaces(chunk)
	// Recompute match offset on collapsed string.
	spans := e.FindHighlightSpans(cleanChunk)
	if len(spans) == 0 {
		return nil
	}

	runes := []rune(cleanChunk)
	anchor := spans[0][0]
	const windowRadius = 70
	start := anchor - windowRadius
	if start < 0 {
		start = 0
	}
	end := anchor + windowRadius + 40
	if end > len(runes) {
		end = len(runes)
	}

	prefix := ""
	suffix := ""
	if start > 0 {
		prefix = "…"
	}
	if end < len(runes) {
		suffix = "…"
	}
	excerpt := prefix + string(runes[start:end]) + suffix
	return []Snippet{
		{
			Source:     source,
			Location:   location,
			Text:       excerpt,
			Highlights: e.FindHighlightSpans(excerpt),
		},
	}
}

type token struct {
	val     string
	negated bool
	isOpOr  bool
}

func tokenize(s string) []token {
	var out []token
	runes := []rune(s)
	n := len(runes)
	i := 0
	for i < n {
		for i < n && unicode.IsSpace(runes[i]) {
			i++
		}
		if i >= n {
			break
		}
		if runes[i] == '|' {
			out = append(out, token{isOpOr: true})
			i++
			continue
		}
		neg := false
		if runes[i] == '-' && i+1 < n && !unicode.IsSpace(runes[i+1]) {
			neg = true
			i++
		}
		if runes[i] == '"' {
			i++
			start := i
			for i < n && runes[i] != '"' {
				i++
			}
			val := string(runes[start:i])
			if i < n && runes[i] == '"' {
				i++
			}
			if val != "" {
				out = append(out, token{val: val, negated: neg})
			}
			continue
		}
		start := i
		for i < n && !unicode.IsSpace(runes[i]) && runes[i] != '|' {
			i++
		}
		word := string(runes[start:i])
		if !neg && word == "OR" {
			out = append(out, token{isOpOr: true})
			continue
		}
		if word != "" {
			out = append(out, token{val: word, negated: neg})
		}
	}
	return out
}

func collapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func mergeSpans(spans [][2]int) [][2]int {
	if len(spans) <= 1 {
		return spans
	}
	// Simple insertion sort since span counts are tiny (<=12).
	for i := 1; i < len(spans); i++ {
		cur := spans[i]
		j := i - 1
		for j >= 0 && (spans[j][0] > cur[0] || (spans[j][0] == cur[0] && spans[j][1] > cur[1])) {
			spans[j+1] = spans[j]
			j--
		}
		spans[j+1] = cur
	}
	out := [][2]int{spans[0]}
	for _, s := range spans[1:] {
		last := &out[len(out)-1]
		if s[0] <= last[1] {
			if s[1] > last[1] {
				last[1] = s[1]
			}
		} else {
			out = append(out, s)
		}
	}
	return out
}
