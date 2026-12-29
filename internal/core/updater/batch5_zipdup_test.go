package updater

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func writeUpdateZipEntries(t *testing.T, names []string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "update.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("PAYLOAD"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBatch5_3_UpdateZipRejectsWindowsTrailingSpaceAndDotAliases(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []string
	}{
		{name: "trailing_space", entries: []string{"OmniForge.exe", "plugins/a.txt", "plugins/a.txt "}},
		{name: "trailing_dot", entries: []string{"OmniForge.exe", "plugins/a.txt", "plugins/a.txt."}},
		{name: "case_and_trailing", entries: []string{"OmniForge.exe", "plugins/A.TXT", "plugins/a.txt ."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zipPath := writeUpdateZipEntries(t, tc.entries)
			extractDir := filepath.Join(t.TempDir(), "extract")
			if _, _, err := extractUpdateZipSafely(zipPath, extractDir); err == nil {
				t.Fatalf("expected extractUpdateZipSafely to reject Windows alias entries %v", tc.entries)
			}
		})
	}
}
