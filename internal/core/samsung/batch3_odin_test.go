package samsung

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func makeLZ4Blob(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := CompressLZ4FrameB6(&buf, bytes.NewReader(plain), uint64(len(plain))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeOdinTar(t *testing.T, members []struct {
	name       string
	data       []byte
	paxRecords map[string]string
}) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test.tar")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for _, m := range members {
		hdr := &tar.Header{
			Name:       m.name,
			Mode:       0o644,
			Size:       int64(len(m.data)),
			Typeflag:   tar.TypeReg,
			PAXRecords: m.paxRecords,
		}
		if len(m.paxRecords) > 0 {
			hdr.Format = tar.FormatPAX
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBatch3_3_OdinLZ4StreamingSingleAndCumulativeLimits(t *testing.T) {
	// 2 MiB of zeros compresses to ~10 KiB with LZ4!
	bombLZ4 := makeLZ4Blob(t, make([]byte, 2<<20))
	tarPath := makeOdinTar(t, []struct {
		name       string
		data       []byte
		paxRecords map[string]string
	}{{name: "boot.img.lz4", data: bombLZ4}})

	origMember := odinMaxMemberBytes
	origTotal := odinMaxTotalBytes
	odinMaxMemberBytes = 128 << 10 // 128 KiB
	odinMaxTotalBytes = 512 << 10
	defer func() {
		odinMaxMemberBytes = origMember
		odinMaxTotalBytes = origTotal
	}()

	outDir := filepath.Join(t.TempDir(), "out_single")
	if _, err := UnpackArchive(context.Background(), tarPath, outDir, true, nil); err == nil {
		t.Fatalf("expected high-ratio LZ4 member to abort mid-stream on single-member cap")
	}
	if entries, _ := os.ReadDir(filepath.Join(outDir, "images")); len(entries) != 0 {
		t.Fatalf("expected partial LZ4 file to be removed on abort, found %d", len(entries))
	}

	// Cumulative limit across multiple members (each 100 KiB <= 128 KiB single cap, but 3*100 KiB > 250 KiB total cap).
	odinMaxMemberBytes = 128 << 10
	odinMaxTotalBytes = 250 << 10
	chunk := makeLZ4Blob(t, bytes.Repeat([]byte("Z"), 100<<10))
	multiTar := makeOdinTar(t, []struct {
		name       string
		data       []byte
		paxRecords map[string]string
	}{
		{name: "p1.img.lz4", data: chunk},
		{name: "p2.img.lz4", data: chunk},
		{name: "p3.img.lz4", data: chunk},
	})
	outMulti := filepath.Join(t.TempDir(), "out_multi")
	if _, err := UnpackArchive(context.Background(), multiTar, outMulti, true, nil); err == nil {
		t.Fatalf("expected multi-member Odin unpack to abort on cumulative total cap")
	}
}

func TestBatch3_4_OdinRejectsParentJunction(t *testing.T) {
	tarPath := makeOdinTar(t, []struct {
		name       string
		data       []byte
		paxRecords map[string]string
	}{{name: "sub/boot.img", data: []byte("BOOT_PAYLOAD")}})

	base := t.TempDir()
	outDir := filepath.Join(base, "out")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outDir, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(outside, "boot.img")
	if err := os.WriteFile(sentinel, []byte("DO_NOT_OVERWRITE"), 0o644); err != nil {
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

	if _, err := UnpackArchive(context.Background(), tarPath, outDir, false, nil); err == nil {
		t.Fatalf("expected Odin UnpackArchive to reject pre-existing parent junction")
	}
	got, _ := os.ReadFile(sentinel)
	if string(got) != "DO_NOT_OVERWRITE" {
		t.Fatalf("outside file overwritten via junction: %q", string(got))
	}
}

func makePAXSparseTarBytes(t *testing.T, name string, realSize int64, data []byte) []byte {
	t.Helper()
	// Build a genuine GNU PAX 0.1 sparse tar stream by writing a raw TypeXHeader ('x') block
	// followed by a regular tar entry (Go's tar.Writer drops GNU.sparse.* from PAXRecords).
	formatPAXRecord := func(k, v string) string {
		rec := " " + k + "=" + v + "\n"
		n := len(rec) + 1
		for {
			s := fmt.Sprintf("%d%s", n, rec)
			if len(s) == n {
				return s
			}
			n = len(s)
		}
	}
	var paxBody bytes.Buffer
	paxBody.WriteString(formatPAXRecord("GNU.sparse.major", "0"))
	paxBody.WriteString(formatPAXRecord("GNU.sparse.minor", "1"))
	paxBody.WriteString(formatPAXRecord("GNU.sparse.name", name))
	paxBody.WriteString(formatPAXRecord("GNU.sparse.realsize", fmt.Sprintf("%d", realSize)))
	paxBody.WriteString(formatPAXRecord("GNU.sparse.map", fmt.Sprintf("0,%d", len(data))))

	writeRawBlock := func(dst *bytes.Buffer, hdrName string, typeflag byte, body []byte) {
		var blk [512]byte
		copy(blk[0:100], hdrName)
		copy(blk[100:108], "0000644\x00")
		copy(blk[108:116], "0000000\x00")
		copy(blk[116:124], "0000000\x00")
		copy(blk[124:136], fmt.Sprintf("%011o\x00", len(body)))
		copy(blk[136:148], "00000000000\x00")
		for i := 148; i < 156; i++ {
			blk[i] = ' '
		}
		blk[156] = typeflag
		copy(blk[257:263], "ustar\x00")
		copy(blk[263:265], "00")
		var sum int
		for _, b := range blk {
			sum += int(b)
		}
		copy(blk[148:156], fmt.Sprintf("%06o\x00 ", sum))
		dst.Write(blk[:])
		dst.Write(body)
		if rem := len(body) % 512; rem != 0 {
			dst.Write(make([]byte, 512-rem))
		}
	}

	var out bytes.Buffer
	writeRawBlock(&out, "PaxHeaders.0/"+name, tar.TypeXHeader, paxBody.Bytes())
	writeRawBlock(&out, name, tar.TypeReg, data)
	out.Write(make([]byte, 1024)) // EOF two zero blocks
	return out.Bytes()
}

func TestBatch3_7_OdinRejectsPAXSparseAndExcessiveEntries(t *testing.T) {
	paxTar := filepath.Join(t.TempDir(), "pax_sparse.tar")
	if err := os.WriteFile(paxTar, makePAXSparseTarBytes(t, "sparse.img", 10<<30, []byte("tiny")), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectArchive(context.Background(), paxTar); err == nil {
		t.Fatalf("expected InspectArchive to reject PAX sparse member")
	}
	if _, err := UnpackArchive(context.Background(), paxTar, filepath.Join(t.TempDir(), "out"), false, nil); err == nil {
		t.Fatalf("expected UnpackArchive to reject PAX sparse member")
	}

	origEntries := odinMaxTarEntries
	odinMaxTarEntries = 3
	defer func() { odinMaxTarEntries = origEntries }()
	manyTar := makeOdinTar(t, []struct {
		name       string
		data       []byte
		paxRecords map[string]string
	}{
		{name: "a.img", data: []byte("1")},
		{name: "b.img", data: []byte("2")},
		{name: "c.img", data: []byte("3")},
		{name: "d.img", data: []byte("4")},
	})
	if _, err := InspectArchive(context.Background(), manyTar); err == nil {
		t.Fatalf("expected InspectArchive to reject > odinMaxTarEntries")
	}
}
