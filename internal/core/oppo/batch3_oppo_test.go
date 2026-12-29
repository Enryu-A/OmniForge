package oppo

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestBatch3_4_OppoRejectsParentJunction(t *testing.T) {
	root := t.TempDir()
	prof := builtinQCProfiles()[0]
	imgA := filepath.Join(root, "boot.img")
	if err := os.WriteFile(imgA, []byte("BOOT_IMG_PAYLOAD_DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	ofpPath := filepath.Join(root, "nested.ofp")
	entries := []EntryInfo{
		{Label: "boot", Filename: "boot.img", RelativePath: "sub/boot.img", EncryptLength: 16},
	}
	if _, err := WriteOFPQC(context.Background(), "TEST", 0x200, prof, entries, []string{imgA}, ofpPath, nil); err != nil {
		t.Fatalf("WriteOFPQC failed: %v", err)
	}

	outDir := filepath.Join(root, "out")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(outDir, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(outside, "boot.img")
	if err := os.WriteFile(sentinel, []byte("SAFE_OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	junc := filepath.Join(outDir, "images", "sub")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", junc, outside).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
	} else {
		if err := os.Symlink(outside, junc); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := UnpackOFPQC(context.Background(), ofpPath, outDir, KeyOptions{Profile: prof.Name}, nil); err == nil {
		t.Fatalf("expected UnpackOFPQC to reject parent junction")
	}
	got, _ := os.ReadFile(sentinel)
	if string(got) != "SAFE_OUTSIDE" {
		t.Fatalf("outside file overwritten via junction: %q", string(got))
	}
}

func TestBatch3_5_OppoXMLEntryCapAndNLogNOverlapAndCancel(t *testing.T) {
	// 1. 60,000-entry XML (> maxOPPOEntries = 50,000) must be rejected quickly during parse.
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="utf-8"?><Profile><Program>`)
	for i := 0; i < 60_000; i++ {
		fmt.Fprintf(&sb, `<image filename="f%d.bin" FileOffsetInSrc="%d" FileSizeInByte="512" />`, i, i*512)
	}
	sb.WriteString(`</Program></Profile>`)
	xmlBytes := []byte(sb.String())

	t0 := time.Now()
	if _, err := parseOFPQCXML(context.Background(), xmlBytes, 512); err == nil {
		t.Fatalf("expected >maxOPPOEntries XML to be rejected")
	}
	if time.Since(t0) > 5*time.Second {
		t.Fatalf("excessive XML rejection took too long: %v", time.Since(t0))
	}

	// 2. Cancelled context aborts XML parsing quickly.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := parseOFPQCXML(cCtx, xmlBytes, 512); err == nil {
		t.Fatalf("expected cancelled context to abort XML parsing")
	}

	// 3. 50,000 non-overlapping entries validate in O(n log n) well under 1s.
	entries := make([]EntryInfo, 50_000)
	for i := range entries {
		// Reverse order to prove sorting handles unsorted entries.
		idx := len(entries) - 1 - i
		entries[i] = EntryInfo{
			RelativePath: fmt.Sprintf("p%d.bin", idx),
			Offset:       int64(idx) * 512,
			FileSize:     512,
		}
	}
	t1 := time.Now()
	if err := validateEntrySpans(context.Background(), entries, int64(len(entries))*512, "OFP"); err != nil {
		t.Fatalf("expected non-overlapping entries to pass, got %v", err)
	}
	if time.Since(t1) > 2*time.Second {
		t.Fatalf("O(n log n) span check took too long: %v", time.Since(t1))
	}

	// 4. Introduce single overlap and verify detection.
	entries[100].Offset = entries[101].Offset + 256
	if err := validateEntrySpans(context.Background(), entries, int64(len(entries))*512, "OFP"); err == nil {
		t.Fatalf("expected overlapping spans to be rejected")
	}
}

func TestBatch3_12_OppoManifestsOmitBuiltinKeysAndStillRepack(t *testing.T) {
	root := t.TempDir()
	img := filepath.Join(root, "boot.img")
	if err := os.WriteFile(img, []byte("BOOT_CONTENT_1234567890"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. QC built-in profile: manifest omits AESKeyHex/AESIVHex, repack still works.
	qcProf := builtinQCProfiles()[0]
	qcPath := filepath.Join(root, "qc.ofp")
	if _, err := WriteOFPQC(context.Background(), "QC_PROJ", 0x200, qcProf,
		[]EntryInfo{{Label: "boot", Filename: "boot.img", RelativePath: "boot.img", EncryptLength: 16}},
		[]string{img}, qcPath, nil); err != nil {
		t.Fatalf("WriteOFPQC failed: %v", err)
	}
	qcOut := filepath.Join(root, "qc_unpacked")
	qcMan, err := UnpackOFPQC(context.Background(), qcPath, qcOut, KeyOptions{Profile: qcProf.Name}, nil)
	if err != nil {
		t.Fatalf("UnpackOFPQC failed: %v", err)
	}
	qcRaw, _ := os.ReadFile(qcMan.ManifestPath)
	if strings.Contains(string(qcRaw), "aesKeyHex") || strings.Contains(string(qcRaw), "aesIvHex") {
		t.Fatalf("QC manifest should not persist built-in AES keys on disk: %s", string(qcRaw))
	}
	if _, err := RepackOFPQCFromManifest(context.Background(), qcOut, qcMan, filepath.Join(root, "qc_repack"), "re.ofp", nil); err != nil {
		t.Fatalf("RepackOFPQCFromManifest failed without persisted built-in key: %v", err)
	}

	// 2. MTK built-in profile: manifest omits AES/Shuffle keys, repack still works.
	mtkProf := builtinMTKProfiles()[0]
	mtkPath := filepath.Join(root, "mtk.ofp")
	if _, err := WriteOFPMTK(context.Background(), "MTK_PROJ", mtkProf,
		[]EntryInfo{{Label: "boot", Filename: "boot.img", RelativePath: "boot.img", EncryptLength: 16}},
		[]string{img}, mtkPath, nil); err != nil {
		t.Fatalf("WriteOFPMTK failed: %v", err)
	}
	mtkOut := filepath.Join(root, "mtk_unpacked")
	mtkMan, err := UnpackOFPMTK(context.Background(), mtkPath, mtkOut, KeyOptions{Profile: mtkProf.Name}, nil)
	if err != nil {
		t.Fatalf("UnpackOFPMTK failed: %v", err)
	}
	mtkRaw, _ := os.ReadFile(mtkMan.ManifestPath)
	if strings.Contains(string(mtkRaw), "aesKeyHex") || strings.Contains(string(mtkRaw), "shuffleKeyHex") {
		t.Fatalf("MTK manifest should not persist built-in keys on disk: %s", string(mtkRaw))
	}
	if _, err := RepackOFPMTKFromManifest(context.Background(), mtkOut, mtkMan, filepath.Join(root, "mtk_repack"), "re.ofp", nil); err != nil {
		t.Fatalf("RepackOFPMTKFromManifest failed without persisted built-in key: %v", err)
	}

	// 3. OZIP: manifest NEVER persists AESKeyHex.
	zipSrc := filepath.Join(root, "ota.zip")
	zf, err := os.Create(zipSrc)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("meta.txt")
	_, _ = w.Write([]byte("hello"))
	_ = zw.Close()
	_ = zf.Close()

	ozipProf := builtinOZIPProfiles()[0]
	ozipPath := filepath.Join(root, "ota.ozip")
	if err := WriteOZIP(context.Background(), zipSrc, ozipProf, ozipPath); err != nil {
		t.Fatalf("WriteOZIP failed: %v", err)
	}
	ozipOut := filepath.Join(root, "ozip_unpacked")
	ozipMan, err := UnpackOZIP(context.Background(), ozipPath, ozipOut, KeyOptions{Profile: ozipProf.Name}, nil)
	if err != nil {
		t.Fatalf("UnpackOZIP failed: %v", err)
	}
	ozipRaw, _ := os.ReadFile(ozipMan.ManifestPath)
	if strings.Contains(string(ozipRaw), "aesKeyHex") {
		t.Fatalf("OZIP manifest must never persist AESKeyHex: %s", string(ozipRaw))
	}
}
