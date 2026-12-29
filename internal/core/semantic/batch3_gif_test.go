package semantic

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func buildCraftedGIFFrame(screenW, screenH, frameW, frameH uint16, frameCount int) []byte {
	var buf bytes.Buffer
	// GIF89a header + Logical Screen Descriptor (with 2-color GCT)
	buf.WriteString("GIF89a")
	_ = binary.Write(&buf, binary.LittleEndian, screenW)
	_ = binary.Write(&buf, binary.LittleEndian, screenH)
	buf.WriteByte(0x80) // GCT flag=1, size=2^(0+1)=2 colors
	buf.WriteByte(0)    // bg color
	buf.WriteByte(0)    // aspect
	buf.Write([]byte{0, 0, 0, 255, 255, 255}) // 2-entry GCT

	for i := 0; i < frameCount; i++ {
		buf.WriteByte(0x2C) // Image Descriptor
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // left
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // top
		_ = binary.Write(&buf, binary.LittleEndian, frameW)
		_ = binary.Write(&buf, binary.LittleEndian, frameH)
		buf.WriteByte(0x00) // packed (no LCT)
		buf.WriteByte(0x02) // LZW min code size
		buf.WriteByte(0x02) // 2-byte sub-block
		buf.Write([]byte{0x4C, 0x01})
		buf.WriteByte(0x00) // block terminator
	}
	buf.WriteByte(0x3B) // Trailer
	return buf.Bytes()
}

func TestBatch3_9_GIFRejectsOversizedFrameAndExcessiveFramesBeforeDecode(t *testing.T) {
	root := t.TempDir()

	// 1. Small 10x10 Logical Screen, but single frame declares 30000x30000 (~900MB if passed to gif.DecodeAll!).
	oversizedGIF := buildCraftedGIFFrame(10, 10, 30000, 30000, 1)
	oversizedPath := filepath.Join(root, "bomb_frame.gif")
	if err := os.WriteFile(oversizedPath, oversizedGIF, 0o644); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if _, err := BuildBootAnimationZIP(BootAnimBuildRequest{
		SourcePaths: []string{oversizedPath},
		OutputDir:   filepath.Join(root, "out1"),
		FPS:         30,
	}); err == nil {
		t.Fatalf("expected crafted 30000x30000 GIF frame to be rejected before decode")
	}
	if time.Since(t0) > time.Second {
		t.Fatalf("oversized GIF frame rejection took too long: %v", time.Since(t0))
	}

	// 2. 601 tiny frames (> maxFrames=600) must be rejected before gif.DecodeAll allocates all frames.
	manyFramesGIF := buildCraftedGIFFrame(4, 4, 4, 4, 601)
	manyPath := filepath.Join(root, "bomb_frames.gif")
	if err := os.WriteFile(manyPath, manyFramesGIF, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildBootAnimationZIP(BootAnimBuildRequest{
		SourcePaths: []string{manyPath},
		OutputDir:   filepath.Join(root, "out2"),
		FPS:         30,
	}); err == nil {
		t.Fatalf("expected 601-frame GIF to be rejected before decode")
	}
}
