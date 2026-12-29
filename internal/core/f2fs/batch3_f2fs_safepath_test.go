package f2fs

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBatch3_4_F2FSRejectsParentJunction(t *testing.T) {
	imgBytes := buildSyntheticF2FSImage(t, []byte("inline"), bytes.Repeat([]byte("D"), 5000), []byte("EVIL_NESTED"), "/target")
	imgPath := filepath.Join(t.TempDir(), "test.f2fs.img")
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	outDir := filepath.Join(base, "out")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	// buildSyntheticF2FSImage creates directory "sub" containing "nested.txt".
	sentinel := filepath.Join(outside, "nested.txt")
	if err := os.WriteFile(sentinel, []byte("KEEP_OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(outDir, "sub")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, outside).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
	} else {
		if err := os.Symlink(outside, junc); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := ExtractF2FS(context.Background(), imgPath, outDir, nil); err == nil {
		t.Fatalf("expected ExtractF2FS to reject pre-existing parent junction")
	}
	got, _ := os.ReadFile(sentinel)
	if string(got) != "KEEP_OUTSIDE" {
		t.Fatalf("outside file overwritten via F2FS junction: %q", string(got))
	}
}
