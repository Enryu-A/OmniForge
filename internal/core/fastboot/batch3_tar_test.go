package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func writePAXSparseTGZ(t *testing.T, memberName string, realSize int64, data []byte) string {
	t.Helper()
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
	paxBody.WriteString(formatPAXRecord("GNU.sparse.name", memberName))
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

	var tarBuf bytes.Buffer
	writeRawBlock(&tarBuf, "PaxHeaders.0/system.img", tar.TypeXHeader, paxBody.Bytes())
	writeRawBlock(&tarBuf, memberName, tar.TypeReg, data)
	tarBuf.Write(make([]byte, 1024))

	p := filepath.Join(t.TempDir(), "pax_sparse.tgz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write(tarBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeFastbootTGZ(t *testing.T, entries []struct {
	name       string
	data       []byte
	paxRecords map[string]string
}) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rom.tgz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:       e.name,
			Mode:       0o644,
			Size:       int64(len(e.data)),
			Typeflag:   tar.TypeReg,
			PAXRecords: e.paxRecords,
		}
		if len(e.paxRecords) > 0 {
			hdr.Format = tar.FormatPAX
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBatch3_7_FastbootRejectsPAXSparseAndExcessiveTarEntries(t *testing.T) {
	paxPath := writePAXSparseTGZ(t, "rom/images/system.img", 8<<30, []byte("tiny"))
	if _, err := Inspect(context.Background(), paxPath, nil); err == nil {
		t.Fatalf("expected fastboot Inspect to reject PAX sparse member")
	}

	// Build a valid fastboot tgz with 6 extra entries, inspect with normal limit, then verify ExtractSelection aborts when limit is exceeded.
	var many []struct {
		name       string
		data       []byte
		paxRecords map[string]string
	}
	many = append(many,
		struct {
			name       string
			data       []byte
			paxRecords map[string]string
		}{name: "rom/flash_all.bat", data: []byte("fastboot flash boot images/boot.img\r\n")},
		struct {
			name       string
			data       []byte
			paxRecords map[string]string
		}{name: "rom/images/boot.img", data: []byte("BOOTDATA")},
	)
	for i := 0; i < 6; i++ {
		many = append(many, struct {
			name       string
			data       []byte
			paxRecords map[string]string
		}{name: fmt.Sprintf("rom/extra_%d.txt", i), data: []byte("x")})
	}
	manyPath := writeFastbootTGZ(t, many)
	prev, err := Inspect(context.Background(), manyPath, nil)
	if err != nil {
		t.Fatalf("Inspect failed: %v", err)
	}

	origCap := maxFastbootTarEntries
	maxFastbootTarEntries = 4
	defer func() { maxFastbootTarEntries = origCap }()

	err = ExtractSelection(context.Background(), prev, prev.Images, nil, func(img Image, r io.Reader) error {
		_, err := io.Copy(io.Discard, r)
		return err
	})
	if err == nil {
		t.Fatalf("expected ExtractSelection to abort when tar entry count exceeds cap")
	}
}
