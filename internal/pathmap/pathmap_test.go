package pathmap

import (
	"os"
	"path/filepath"
	"testing"

	"filesearch/internal/config"
)

func TestMapperSecurityAndQuMagieMapping(t *testing.T) {
	tmp := t.TempDir()
	photosDir := filepath.Join(tmp, "Photos")
	outsideDir := filepath.Join(tmp, "Secret")
	if err := os.MkdirAll(filepath.Join(photosDir, "2025"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outsideDir, "pw.txt")
	if err := os.WriteFile(secretFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(photosDir, "escape.txt")
	if err := os.Symlink(secretFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	m := New([]config.RootConfig{
		{Name: "Photos", Label: "Photos", AbsPath: photosDir},
	}, []string{"@Recycle"}, "192.168.1.100")

	// Valid resolution.
	abs, norm, _, err := m.Resolve("/Photos/2025", true)
	if err != nil || norm != "/Photos/2025" || abs != filepath.Join(photosDir, "2025") {
		t.Fatalf("unexpected resolve result: abs=%s norm=%s err=%v", abs, norm, err)
	}

	// Path traversal blocked.
	if _, _, _, err := m.Resolve("/Photos/../Secret/pw.txt", false); err == nil {
		t.Fatal("expected traversal to be rejected")
	}

	// Symlink escape blocked when verifySymlink=true.
	if _, _, _, err := m.Resolve("/Photos/escape.txt", true); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}

	// QuMagie alignment.
	logical, ok := m.FromQuMagie("Photos/2025/", "a.heic")
	if !ok || logical != "/Photos/2025/a.heic" {
		t.Fatalf("unexpected FromQuMagie: %s %v", logical, ok)
	}
	prefix, err := m.ToQuMagiePrefix("/Photos/2025")
	if err != nil || prefix != "Photos/2025/" {
		t.Fatalf("unexpected ToQuMagiePrefix: %s %v", prefix, err)
	}

	// Deduplicating nested search roots.
	roots, err := m.NormalizeSearchRoots([]string{"/Photos/2025", "/Photos"})
	if err != nil || len(roots) != 1 || roots[0] != "/Photos" {
		t.Fatalf("expected compacted root [/Photos], got %v (%v)", roots, err)
	}
}
