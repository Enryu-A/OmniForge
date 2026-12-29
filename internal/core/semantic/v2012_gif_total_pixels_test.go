package semantic

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildSyntheticMultiFrameGIF creates a tiny valid-structure GIF byte stream containing frameCount
// Image Descriptors of size (frameW x frameH) with minimal empty LZW sub-blocks so tests can
// deterministically verify pre-decode cumulative pixel caps without allocating gigabytes of RAM.
func buildSyntheticMultiFrameGIF(screenW, screenH, frameW, frameH, frameCount int) []byte {
	var b bytes.Buffer
	b.WriteString("GIF89a")
	_ = binary.Write(&b, binary.LittleEndian, uint16(screenW))
	_ = binary.Write(&b, binary.LittleEndian, uint16(screenH))
	b.WriteByte(0x80) // Global color table flag, 2 entries (6 bytes)
	b.WriteByte(0x00) // Background color index
	b.WriteByte(0x00) // Pixel aspect ratio
	b.Write([]byte{0, 0, 0, 255, 255, 255})

	for i := 0; i < frameCount; i++ {
		b.WriteByte(0x2C) // Image Descriptor
		_ = binary.Write(&b, binary.LittleEndian, uint16(0))
		_ = binary.Write(&b, binary.LittleEndian, uint16(0))
		_ = binary.Write(&b, binary.LittleEndian, uint16(frameW))
		_ = binary.Write(&b, binary.LittleEndian, uint16(frameH))
		b.WriteByte(0x00) // No local color table
		b.WriteByte(0x02) // LZW min code size
		b.WriteByte(0x00) // Zero-length sub-block terminator
	}
	b.WriteByte(0x3B) // GIF Trailer
	return b.Bytes()
}

func TestV2012_3_3_RejectsMultiFrameCumulativePixelBombBeforeDecode(t *testing.T) {
	// Each frame is 3000x3000 = 9,000,000 pixels (below 12M single-frame cap),
	// and frameCount is 100 (below 600 frame-count cap),
	// but cumulative total is 900,000,000 pixels (> 256,000,000 maxGIFTotalPixels).
	raw := buildSyntheticMultiFrameGIF(3000, 3000, 3000, 3000, 100)

	err := validateGIFBeforeDecode(raw, 4096, 12_000_000, 600)
	if err == nil {
		t.Fatalf("expected validateGIFBeforeDecode to reject 100x(3000x3000) cumulative pixel bomb")
	}
	if !strings.Contains(err.Error(), "累计总像素") {
		t.Fatalf("expected cumulative pixel cap error, got: %v", err)
	}

	// Also verify end-to-end BuildBootAnimationZIP rejects before gif.DecodeAll and leaves no output ZIP.
	tmp := t.TempDir()
	gifPath := filepath.Join(tmp, "bomb.gif")
	if err := os.WriteFile(gifPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "out")
	_, bErr := BuildBootAnimationZIP(BootAnimBuildRequest{
		SourcePaths: []string{gifPath},
		OutputDir:   outDir,
		FileName:    "bootanimation.zip",
		FPS:         30,
	})
	if bErr == nil {
		t.Fatalf("BuildBootAnimationZIP must reject cumulative pixel bomb GIF")
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Fatalf("expected no partial zip left in outDir after rejection, found %d files", len(entries))
	}

	// Normal small multi-frame GIF (10 frames x 64x64 = 40,960 pixels) must still pass validation.
	smallRaw := buildSyntheticMultiFrameGIF(64, 64, 64, 64, 10)
	if err := validateGIFBeforeDecode(smallRaw, 4096, 12_000_000, 600); err != nil {
		t.Fatalf("small valid GIF should pass validateGIFBeforeDecode, got: %v", err)
	}
}
