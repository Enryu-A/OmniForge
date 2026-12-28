package semantic

import (
	"archive/zip"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildBootAnimationZIPStrictlyStoreMethod(t *testing.T) {
	srcDir := t.TempDir()
	outDir := t.TempDir()

	var frames []string
	for i := 0; i < 3; i++ {
		p := filepath.Join(srcDir, "frame_"+string(rune('1'+i))+".png")
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 16, 16))
		img.Set(0, 0, color.RGBA{R: uint8(50 * i), G: 120, B: 200, A: 255})
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		frames = append(frames, p)
	}

	res, err := BuildBootAnimationZIP(BootAnimBuildRequest{
		SourcePaths: frames,
		FPS:         30,
		LoopForever: true,
		OutputDir:   outDir,
		FileName:    "test_bootanim.zip",
	})
	if err != nil {
		t.Fatalf("BuildBootAnimationZIP failed: %v", err)
	}
	if res.FrameCount != 3 || res.Width != 16 || res.Height != 16 {
		t.Fatalf("unexpected result: %+v", res)
	}

	zr, err := zip.OpenReader(res.ZipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	if len(zr.File) != 4 { // desc.txt + 3 frames
		t.Fatalf("expected 4 zip entries, got %d", len(zr.File))
	}
	for _, f := range zr.File {
		if f.Method != zip.Store {
			t.Fatalf("entry %s used compression method %d, must be zip.Store (0)", f.Name, f.Method)
		}
	}
}
