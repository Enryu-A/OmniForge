//go:build windows

package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReserveUniquePreservesDotsInDirectoryNames(t *testing.T) {
	tmp := t.TempDir()
	dirWithDots := filepath.Join(tmp, "miui_V14.0.8")
	if err := os.MkdirAll(dirWithDots, 0o755); err != nil {
		t.Fatal(err)
	}
	got, renamed, err := ReserveUniqueDir(dirWithDots)
	if err != nil {
		t.Fatalf("ReserveUniqueDir failed: %v", err)
	}
	if !renamed {
		t.Fatalf("expected renamed=true for existing directory")
	}
	want := filepath.Join(tmp, "miui_V14.0.8-2")
	if got != want {
		t.Fatalf("directory unique path = %q, want %q", got, want)
	}

	// Regular files with compound extension should still insert -2 before extension.
	filePath := filepath.Join(tmp, "rom_v1.tar.gz")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, gotFile, renamedFile, err := ReserveUniqueFile(filePath, 0o644)
	if err != nil || !renamedFile {
		t.Fatalf("file unique path err=%v renamed=%v", err, renamedFile)
	}
	_ = f.Close()
	if wantFile := filepath.Join(tmp, "rom_v1-2.tar.gz"); gotFile != wantFile {
		t.Fatalf("file unique path = %q, want %q", gotFile, wantFile)
	}
}

func TestParseWinProxyServerSupportsSocksFallback(t *testing.T) {
	u, err := parseWinProxyServer("socks=127.0.0.1:1080", "https")
	if err != nil {
		t.Fatalf("parseWinProxyServer error: %v", err)
	}
	if u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("parsed socks proxy = %v, want socks5://127.0.0.1:1080", u)
	}

	u2, err := parseWinProxyServer("http=127.0.0.1:7890;socks=127.0.0.1:1080", "https")
	if err != nil || u2 == nil || u2.String() != "http://127.0.0.1:7890" {
		t.Fatalf("http fallback should take priority over socks, got %v (err=%v)", u2, err)
	}
}
