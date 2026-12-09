package pathmap

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"filesearch/internal/config"
)

var (
	ErrInvalidPath = errors.New("invalid path")
	ErrOutsideRoot = errors.New("path outside configured roots")
)

// Root describes a whitelisted share root after symlink normalization.
type Root struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	LogicalPath string `json:"logical_path"`
	AbsPath     string `json:"-"`
	RealPath    string `json:"-"`
}

// Mapper safely translates between logical NAS paths (/Documents/...),
// container paths (/nas/Documents/...), and QuMagie relative paths (Documents/...).
// It supports concurrent hot-reload via Update().
type Mapper struct {
	mu          sync.RWMutex
	roots       []Root
	byName      map[string]Root
	ignoreNames map[string]bool
	ignoreList  []string
	smbHost     string
}

// New constructs a Mapper from configured roots and ignored directory/file names.
func New(roots []config.RootConfig, ignoreNames []string, smbHost string) *Mapper {
	m := &Mapper{smbHost: smbHost}
	m.Update(roots, ignoreNames)
	return m
}

// Update atomically replaces configured roots and ignore names for zero-downtime settings reload.
func (m *Mapper) Update(roots []config.RootConfig, ignoreNames []string) {
	byName := make(map[string]Root, len(roots))
	builtRoots := make([]Root, 0, len(roots))
	ignoreMap := make(map[string]bool, len(ignoreNames))
	ignoreList := make([]string, 0, len(ignoreNames))
	for _, n := range ignoreNames {
		if s := strings.TrimSpace(n); s != "" && !ignoreMap[s] {
			ignoreMap[s] = true
			ignoreList = append(ignoreList, s)
		}
	}
	for _, rc := range roots {
		name := strings.Trim(strings.TrimSpace(rc.Name), "/")
		if name == "" || rc.AbsPath == "" {
			continue
		}
		abs, err := filepath.Abs(rc.AbsPath)
		if err != nil {
			continue
		}
		realPath, err := filepath.EvalSymlinks(abs)
		if err != nil {
			realPath = abs
		}
		label := rc.Label
		if label == "" {
			label = name
		}
		r := Root{
			Name:        name,
			Label:       label,
			LogicalPath: "/" + name,
			AbsPath:     abs,
			RealPath:    realPath,
		}
		builtRoots = append(builtRoots, r)
		byName[name] = r
	}
	m.mu.Lock()
	m.roots = builtRoots
	m.byName = byName
	m.ignoreNames = ignoreMap
	m.ignoreList = ignoreList
	m.mu.Unlock()
}

// Roots returns all configured roots in display order.
func (m *Mapper) Roots() []Root {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Root, len(m.roots))
	copy(out, m.roots)
	return out
}

// IgnoreNames returns a copy of all configured ignored names.
func (m *Mapper) IgnoreNames() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.ignoreList))
	copy(out, m.ignoreList)
	return out
}

// IsIgnored reports whether a directory or file base name should be skipped during traversal.
func (m *Mapper) IsIgnored(name string) bool {
	m.mu.RLock()
	ok := m.ignoreNames[name]
	m.mu.RUnlock()
	return ok
}

// NormalizeLogical cleans a logical path like "/Photos/2026/" -> "/Photos/2026".
func NormalizeLogical(logicalPath string) (string, error) {
	if strings.ContainsRune(logicalPath, '\x00') {
		return "", ErrInvalidPath
	}
	s := strings.ReplaceAll(strings.TrimSpace(logicalPath), "\\", "/")
	if s == "" || s == "/" {
		return "", ErrInvalidPath
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	// Reject explicit traversal segments before Clean hides them.
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", ErrInvalidPath
		}
	}
	cleaned := path.Clean(s)
	if cleaned == "/" || cleaned == "." {
		return "", ErrInvalidPath
	}
	return cleaned, nil
}

// Resolve translates a logical path into an absolute filesystem path within the whitelist.
// If verifySymlink is true, it verifies the resolved real path does not escape its root.
func (m *Mapper) Resolve(logicalPath string, verifySymlink bool) (absPath string, cleanedLogical string, root Root, err error) {
	cleanedLogical, err = NormalizeLogical(logicalPath)
	if err != nil {
		return "", "", Root{}, err
	}
	trimmed := strings.TrimPrefix(cleanedLogical, "/")
	parts := strings.SplitN(trimmed, "/", 2)
	m.mu.RLock()
	root, ok := m.byName[parts[0]]
	m.mu.RUnlock()
	if !ok {
		return "", "", Root{}, fmt.Errorf("%w: %s", ErrOutsideRoot, cleanedLogical)
	}

	if len(parts) == 1 || parts[1] == "" {
		absPath = root.AbsPath
	} else {
		absPath = filepath.Join(root.AbsPath, filepath.FromSlash(parts[1]))
	}

	// Ensure lexical containment inside root.AbsPath.
	if !isWithin(absPath, root.AbsPath) {
		return "", "", Root{}, ErrOutsideRoot
	}

	if verifySymlink {
		realTarget, err := filepath.EvalSymlinks(absPath)
		if err != nil {
			return "", "", Root{}, err
		}
		if !isWithin(realTarget, root.RealPath) {
			return "", "", Root{}, ErrOutsideRoot
		}
	}

	return absPath, cleanedLogical, root, nil
}

// ToLogical converts an absolute path inside a known root to its logical path (/Root/sub/file).
func (m *Mapper) ToLogical(absPath string) (string, error) {
	abs, err := filepath.Abs(absPath)
	if err != nil {
		return "", err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.roots {
		if isWithin(abs, r.AbsPath) {
			rel, err := filepath.Rel(r.AbsPath, abs)
			if err != nil {
				return "", err
			}
			if rel == "." {
				return "/" + r.Name, nil
			}
			return "/" + r.Name + "/" + filepath.ToSlash(rel), nil
		}
	}
	return "", ErrOutsideRoot
}

// FromQuMagie converts QuMagie's dirTable.cFullPath + cFileName (e.g., "Photos/2026/", "a.jpg")
// into a logical path ("/Photos/2026/a.jpg") if its top-level share is mounted.
func (m *Mapper) FromQuMagie(cFullPath, cFileName string) (logical string, ok bool) {
	dir := strings.Trim(strings.ReplaceAll(cFullPath, "\\", "/"), "/")
	if dir == "" {
		return "", false
	}
	top := strings.SplitN(dir, "/", 2)[0]
	m.mu.RLock()
	_, exists := m.byName[top]
	m.mu.RUnlock()
	if !exists {
		return "", false
	}
	full := "/" + dir
	if cFileName != "" {
		full = path.Join(full, cFileName)
	}
	cleaned, err := NormalizeLogical(full)
	if err != nil {
		return "", false
	}
	return cleaned, true
}

// ToQuMagiePrefix converts a logical path ("/Photos/2026") to QuMagie dirTable prefix ("Photos/2026/").
func (m *Mapper) ToQuMagiePrefix(logicalPath string) (string, error) {
	cleaned, err := NormalizeLogical(logicalPath)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimPrefix(cleaned, "/")
	top := strings.SplitN(trimmed, "/", 2)[0]
	m.mu.RLock()
	_, exists := m.byName[top]
	m.mu.RUnlock()
	if !exists {
		return "", ErrOutsideRoot
	}
	if !strings.HasSuffix(trimmed, "/") {
		trimmed += "/"
	}
	return trimmed, nil
}

// NormalizeSearchRoots validates requested roots; if empty, returns all configured roots.
// Overlapping child paths are deduplicated when a parent is already selected.
func (m *Mapper) NormalizeSearchRoots(requested []string) ([]string, error) {
	if len(requested) == 0 {
		roots := m.Roots()
		out := make([]string, 0, len(roots))
		for _, r := range roots {
			out = append(out, r.LogicalPath)
		}
		return out, nil
	}

	cleaned := make([]string, 0, len(requested))
	seen := make(map[string]bool)
	for _, r := range requested {
		_, norm, _, err := m.Resolve(r, false)
		if err != nil {
			return nil, err
		}
		if !seen[norm] {
			seen[norm] = true
			cleaned = append(cleaned, norm)
		}
	}
	sort.Strings(cleaned)

	// Deduplicate nested paths (e.g. ["/Photos", "/Photos/2026"] -> ["/Photos"]).
	var compact []string
	for _, p := range cleaned {
		covered := false
		for _, prev := range compact {
			if p == prev || strings.HasPrefix(p, prev+"/") {
				covered = true
				break
			}
		}
		if !covered {
			compact = append(compact, p)
		}
	}
	return compact, nil
}

// SMBPath returns a copy-friendly smb:// URL for the given logical path.
func (m *Mapper) SMBPath(logicalPath string) string {
	host := m.smbHost
	if host == "" {
		host = "192.168.1.100"
	}
	return "smb://" + host + logicalPath
}

func isWithin(target, base string) bool {
	if target == base {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(base, sep) {
		base += sep
	}
	return strings.HasPrefix(target, base)
}
