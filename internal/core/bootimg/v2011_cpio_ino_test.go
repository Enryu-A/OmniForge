package bootimg

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func buildRawNewcEntry(name string, ino, mode, nlink uint32, data []byte) []byte {
	var buf bytes.Buffer
	nameBytes := append([]byte(name), 0)
	hdr := fmt.Sprintf(
		"070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X",
		ino, mode, 0, 0, nlink, 0, uint32(len(data)), 0, 0, 0, 0, uint32(len(nameBytes)), 0,
	)
	buf.WriteString(hdr)
	buf.Write(nameBytes)
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
	buf.Write(data)
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
	return buf.Bytes()
}

func TestV2011_2_3_SameInoDifferentPayloadDoesNotClobber(t *testing.T) {
	// Construct a raw CPIO where:
	// 1. a.txt and b.txt share Ino=100 (Nlink=1) with DIFFERENT payloads.
	// 2. c.txt and d.txt share Ino=200 (Nlink=2) with DIFFERENT payloads (crafted collision).
	// 3. hl1.bin and hl2.bin share Ino=300 (Nlink=2) with IDENTICAL payload (true SVR4 hardlink: first filesize=0, last carries payload).
	var raw bytes.Buffer
	raw.Write(buildRawNewcEntry("a.txt", 100, cpioModeReg|0o644, 1, []byte("PAYLOAD_A_111")))
	raw.Write(buildRawNewcEntry("b.txt", 100, cpioModeReg|0o644, 1, []byte("PAYLOAD_B_222")))
	raw.Write(buildRawNewcEntry("c.txt", 200, cpioModeReg|0o644, 2, []byte("PAYLOAD_C_333")))
	raw.Write(buildRawNewcEntry("d.txt", 200, cpioModeReg|0o644, 2, []byte("PAYLOAD_D_444")))
	raw.Write(buildRawNewcEntry("hl1.bin", 300, cpioModeReg|0o755, 2, nil))
	raw.Write(buildRawNewcEntry("hl2.bin", 300, cpioModeReg|0o755, 2, []byte("SHARED_HARDLINK_PAYLOAD")))
	raw.Write(buildRawNewcEntry("TRAILER!!!", 0, 0, 1, nil))

	entries, err := ParseNewcCPIO(raw.Bytes())
	if err != nil {
		t.Fatalf("ParseNewcCPIO failed: %v", err)
	}

	root := t.TempDir()
	rdDir := filepath.Join(root, "ramdisk")
	manifestPath := filepath.Join(root, "manifest.json")
	if _, err := extractCPIOEntriesToDir(entries, root, rdDir, manifestPath); err != nil {
		t.Fatalf("extractCPIOEntriesToDir failed: %v", err)
	}

	assertFile := func(rel, want string) os.FileInfo {
		t.Helper()
		p := filepath.Join(rdDir, rel)
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("%s content mismatch: got %q, want %q", rel, string(got), want)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		return fi
	}

	fiA := assertFile("a.txt", "PAYLOAD_A_111")
	fiB := assertFile("b.txt", "PAYLOAD_B_222")
	if os.SameFile(fiA, fiB) {
		t.Fatalf("a.txt and b.txt with distinct payloads must NOT be hardlinked together")
	}

	fiC := assertFile("c.txt", "PAYLOAD_C_333")
	fiD := assertFile("d.txt", "PAYLOAD_D_444")
	if os.SameFile(fiC, fiD) {
		t.Fatalf("c.txt and d.txt with distinct payloads must NOT be hardlinked together")
	}

	fiH1 := assertFile("hl1.bin", "SHARED_HARDLINK_PAYLOAD")
	fiH2 := assertFile("hl2.bin", "SHARED_HARDLINK_PAYLOAD")
	if !os.SameFile(fiH1, fiH2) {
		t.Fatalf("valid SVR4 hardlinks hl1.bin and hl2.bin should still deduplicate via os.Link")
	}
}
