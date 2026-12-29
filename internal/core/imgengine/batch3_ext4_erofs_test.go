package imgengine

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/fsctx"
)

func buildSmallExt4ForTest(t *testing.T, engine *Engine, files map[string][]byte) string {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	meta := filepath.Join(root, "ctx")
	fsCfg := map[string]fsctx.FsConfigEntry{
		"": {UID: 0, GID: 0, Mode: 0o755},
	}
	for rel, data := range files {
		full := filepath.Join(tree, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
		// Register all ancestor dirs + file in FsConfig.
		dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
		for dir != "" && dir != "." {
			fsCfg[dir] = fsctx.FsConfigEntry{UID: 0, GID: 0, Mode: 0o755}
			next := filepath.ToSlash(filepath.Dir(filepath.FromSlash(dir)))
			if next == dir {
				break
			}
			dir = next
		}
		fsCfg[rel] = fsctx.FsConfigEntry{UID: 0, GID: 0, Mode: 0o644}
	}
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:     "testpart",
			FilesystemType:    "ext4",
			BlockSize:         4096,
			LogicalImageBytes: 8 << 20,
			FilesystemBytes:   8 << 20,
			VolumeLabel:       "testpart",
		},
		FsConfig: fsCfg,
	}
	if err := bundle.Save(meta); err != nil {
		t.Fatal(err)
	}
	outImg := filepath.Join(root, "testpart.img")
	res, err := engine.RepackExt4(ctx, Ext4RepackRequest{
		WorkTreeDir: tree,
		ContextDir:  meta,
		OutputPath:  outImg,
		ToolsDir:    filepath.Join(root, "tools"),
	}, nil)
	if err != nil {
		t.Fatalf("RepackExt4 fixture build failed: %v", err)
	}
	return res.ImagePath
}

func TestBatch3_4_Ext4UnpackRejectsParentJunction(t *testing.T) {
	engine := New(nil, nil, nil)
	imgPath := buildSmallExt4ForTest(t, engine, map[string][]byte{
		"sub/hello.txt": []byte("FROM_EXT4"),
	})

	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(outside, "hello.txt")
	if err := os.WriteFile(sentinel, []byte("OUTSIDE_OK"), 0o644); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(workDir, "sub")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, outside).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
	} else {
		if err := os.Symlink(outside, junc); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := engine.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:   imgPath,
		WorkTreeDir: workDir,
		ContextDir:  filepath.Join(base, "ctx"),
	}, nil); err == nil {
		t.Fatalf("expected ext4 UnpackImage to reject pre-existing parent junction")
	}
	got, _ := os.ReadFile(sentinel)
	if string(got) != "OUTSIDE_OK" {
		t.Fatalf("outside file overwritten via ext4 junction: %q", string(got))
	}
}

func TestBatch3_8_Ext4UnpackCumulativeSizeAndDepthLimits(t *testing.T) {
	engine := New(nil, nil, nil)

	// 1. Cumulative byte cap enforced during copy.
	bigImg := buildSmallExt4ForTest(t, engine, map[string][]byte{
		"a.bin": bytes.Repeat([]byte("X"), 128*1024),
	})
	origBytes := maxExt4ExtractBytes
	maxExt4ExtractBytes = 32 * 1024
	_, err := engine.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:   bigImg,
		WorkTreeDir: filepath.Join(t.TempDir(), "work_size"),
		ContextDir:  filepath.Join(t.TempDir(), "ctx_size"),
	}, nil)
	maxExt4ExtractBytes = origBytes
	if err == nil {
		t.Fatalf("expected ext4 UnpackImage to abort when exceeding maxExt4ExtractBytes")
	}

	// 2. Directory depth cap enforced during traversal.
	deepRel := "d1/d2/d3/d4/d5/d6/leaf.txt"
	deepImg := buildSmallExt4ForTest(t, engine, map[string][]byte{
		deepRel: []byte("deep"),
	})
	origDepth := maxExt4ExtractDepth
	maxExt4ExtractDepth = 3
	_, err = engine.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:   deepImg,
		WorkTreeDir: filepath.Join(t.TempDir(), "work_depth"),
		ContextDir:  filepath.Join(t.TempDir(), "ctx_depth"),
	}, nil)
	maxExt4ExtractDepth = origDepth
	if err == nil {
		t.Fatalf("expected ext4 UnpackImage to abort when exceeding maxExt4ExtractDepth")
	}
}

func TestBatch3_13_Inode128BoundsAndRoundtrip(t *testing.T) {
	engine := New(nil, nil, nil)
	baseImg := buildSmallExt4ForTest(t, engine, map[string][]byte{
		"etc/test.conf": []byte("k=v\n"),
	})
	origBytes, err := os.ReadFile(baseImg)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Crafted superblock with s_inode_size = 0 and s_inode_size = 64 must return error without panicking.
	for _, badSize := range []uint16{0, 64} {
		t.Run(fmt.Sprintf("inodeSize_%d", badSize), func(t *testing.T) {
			crafted := append([]byte(nil), origBytes...)
			// ext4 superblock starts at offset 1024; s_inode_size is at superblock offset 0x58 (88).
			binary.LittleEndian.PutUint16(crafted[1024+0x58:1024+0x5a], badSize)
			badPath := filepath.Join(t.TempDir(), fmt.Sprintf("bad_%d.img", badSize))
			if err := os.WriteFile(badPath, crafted, 0o644); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(badPath)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			// Must not panic!
			if fsys, rErr := ext4.Read(file.New(f, true), st.Size(), 0, 512); rErr == nil {
				_, statErr := fsys.Stat(".")
				if statErr == nil {
					t.Fatalf("expected error reading crafted ext4 with s_inode_size=%d", badSize)
				}
			}
		})
	}

	// 2. Real 128-byte inode ext4 image created with bundled mke2fs -I 128 -> Unpack -> edit -> RepackExt4 -> Unpack roundtrip.
	toolsDir := filepath.Join(t.TempDir(), "tools")
	tools, err := engine.tools.EnsureExt4Tools(toolsDir)
	if err != nil {
		t.Skipf("ext4 tools unavailable: %v", err)
	}
	srcDir := filepath.Join(t.TempDir(), "src128")
	if err := os.MkdirAll(filepath.Join(srcDir, "persist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "persist", "cal.dat"), []byte("INODE128_ORIG"), 0o644); err != nil {
		t.Fatal(err)
	}
	img128 := filepath.Join(t.TempDir(), "persist128.img")
	cmd := exec.Command(tools.E2fsprogsExe, "--unpin-program=mke2fs", "-F", "-q", "-t", "ext4", "-b", "4096", "-I", "128", "-O", "^has_journal,^metadata_csum", "-d", srcDir, img128, "4M")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mke2fs -I 128 failed: %v (%s)", err, string(out))
	}
	// Confirm superblock actually has s_inode_size == 128.
	raw128, err := os.ReadFile(img128)
	if err != nil {
		t.Fatal(err)
	}
	if gotInodeSz := binary.LittleEndian.Uint16(raw128[1024+0x58 : 1024+0x5a]); gotInodeSz != 128 {
		t.Fatalf("expected 128-byte inode image, got s_inode_size=%d", gotInodeSz)
	}

	work1 := filepath.Join(t.TempDir(), "unpack1")
	ctx1 := filepath.Join(t.TempDir(), "ctx1")
	if _, err := engine.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:   img128,
		WorkTreeDir: work1,
		ContextDir:  ctx1,
	}, nil); err != nil {
		t.Fatalf("UnpackImage on 128B inode ext4 failed: %v", err)
	}
	gotOrig, err := os.ReadFile(filepath.Join(work1, "persist", "cal.dat"))
	if err != nil || string(gotOrig) != "INODE128_ORIG" {
		t.Fatalf("128B inode unpack content mismatch: got=%q err=%v", string(gotOrig), err)
	}

	// Modify file, repack via RepackExt4, and unpack again to confirm lossless roundtrip.
	if err := os.WriteFile(filepath.Join(work1, "persist", "cal.dat"), []byte("INODE128_EDITED"), 0o644); err != nil {
		t.Fatal(err)
	}
	repackedImg := filepath.Join(t.TempDir(), "persist_repacked.img")
	if _, err := engine.RepackExt4(context.Background(), Ext4RepackRequest{
		WorkTreeDir: work1,
		ContextDir:  ctx1,
		OutputPath:  repackedImg,
		ToolsDir:    toolsDir,
	}, nil); err != nil {
		t.Fatalf("RepackExt4 from 128B inode unpacked tree failed: %v", err)
	}
	work2 := filepath.Join(t.TempDir(), "unpack2")
	if _, err := engine.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:   repackedImg,
		WorkTreeDir: work2,
		ContextDir:  filepath.Join(t.TempDir(), "ctx2"),
	}, nil); err != nil {
		t.Fatalf("roundtrip UnpackImage failed: %v", err)
	}
	gotEdited, err := os.ReadFile(filepath.Join(work2, "persist", "cal.dat"))
	if err != nil || string(gotEdited) != "INODE128_EDITED" {
		t.Fatalf("roundtrip edited content mismatch: got=%q err=%v", string(gotEdited), err)
	}
}
