package f2fs

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestBatch5_5_34_F2FSSymlinkFailureIsCountedAndReported(t *testing.T) {
	imgBytes := buildSyntheticF2FSImage(t, []byte("inline"), bytes.Repeat([]byte("D"), 5000), []byte("nested"), "../target")

	// Locate symlink inode block (ino=8 -> mainBlkAddr + 9 = 112 + 9 = 121 in buildSyntheticF2FSImage)
	// and turn it into a non-inline symlink referencing an out-of-bounds block address so writeInodeDataTo fails!
	ra := bytes.NewReader(imgBytes)
	fs, err := openF2FS(ra, int64(len(imgBytes)))
	if err != nil {
		t.Fatal(err)
	}
	symBlkAddr, err := fs.lookupNAT(8)
	if err != nil {
		t.Fatal(err)
	}
	symOff := int(symBlkAddr) * F2FSBlockSize
	imgBytes[symOff+3] = 0 // Clear inodeInlineData so reader uses direct block addr
	binary.LittleEndian.PutUint64(imgBytes[symOff+16:symOff+24], 32)
	binary.LittleEndian.PutUint32(imgBytes[symOff+360:symOff+364], 999999) // Out-of-bounds block!

	imgPath := filepath.Join(t.TempDir(), "broken_sym.f2fs.img")
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := ExtractF2FS(context.Background(), imgPath, filepath.Join(t.TempDir(), "out"), nil)
	if err != nil {
		t.Fatalf("ExtractF2FS failed unexpectedly: %v", err)
	}
	if res.SymlinksFailed != 1 || len(res.SymlinkFailures) != 1 {
		t.Fatalf("expected 1 reported symlink failure, got failed=%d failures=%v", res.SymlinksFailed, res.SymlinkFailures)
	}
}
