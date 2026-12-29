package romdiff

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"omniforge/internal/core/apperr"
)

const (
	maxTextDiffBytes = 2 << 20 // 2 MiB max per text file for inline diff
	maxDiffLinesOut  = 400
	maxDiffInputLine = 4000 // Guard O(N*M) LCS memory/time on huge generated files
)

// PropKeyChange represents a single added, removed, or modified key=value entry in a .prop file.
type PropKeyChange struct {
	Key    string `json:"key"`
	Status string `json:"status"` // added | removed | modified
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// DiffLine represents one line in a unified text diff hunk.
type DiffLine struct {
	Op      string `json:"op"` // hunk | ctx | add | del
	OldLine int    `json:"oldLine,omitempty"`
	NewLine int    `json:"newLine,omitempty"`
	Text    string `json:"text"`
}

// FileContentDiff describes exact human-readable content differences for one changed path.
type FileContentDiff struct {
	Path         string          `json:"path"`
	Category     string          `json:"category"`
	Kind         string          `json:"kind"` // prop | text | binary | symlink
	Summary      string          `json:"summary"`
	BeforeBytes  int64           `json:"beforeBytes"`
	AfterBytes   int64           `json:"afterBytes"`
	AddedLines   int             `json:"addedLines"`
	RemovedLines int             `json:"removedLines"`
	Truncated    bool            `json:"truncated,omitempty"`
	Note         string          `json:"note,omitempty"`
	PropChanges  []PropKeyChange `json:"propChanges,omitempty"`
	Lines        []DiffLine      `json:"lines,omitempty"`
}

// PropFileDiffSummary aggregates key-level prop diffs for a single changed .prop file.
type PropFileDiffSummary struct {
	Path    string          `json:"path"`
	Status  string          `json:"status"`
	Changes []PropKeyChange `json:"changes"`
}

// ClassifyCategory assigns a semantic modding category to a relative path and entry metadata.
func ClassifyCategory(relPath string, before, after *Entry) string {
	if (before != nil && before.Format != "") || (after != nil && after.Format != "") {
		return "partition"
	}
	low := strings.ToLower(filepath.ToSlash(relPath))
	base := path.Base(low)
	switch {
	case strings.HasSuffix(low, ".img") || strings.HasSuffix(low, ".bin") && strings.Contains(low, "images/"):
		return "partition"
	case strings.HasSuffix(base, ".prop") || base == "prop.default" || base == "default.prop":
		return "prop"
	case strings.Contains(low, "/vintf/") || strings.HasSuffix(base, ".xml"):
		return "vintf_xml"
	case strings.HasPrefix(base, "fstab") || strings.HasSuffix(base, ".rc") ||
		strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".bat") ||
		strings.HasSuffix(base, ".cfg") || strings.HasSuffix(base, ".conf") ||
		strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".ini") ||
		strings.HasSuffix(base, ".txt") || strings.HasSuffix(base, ".yaml") ||
		strings.HasSuffix(base, ".yml"):
		return "script_fstab"
	case strings.HasSuffix(base, ".te") || strings.HasSuffix(base, ".cil") ||
		strings.Contains(base, "contexts") || strings.Contains(base, "sepolicy"):
		return "selinux"
	case strings.HasSuffix(base, ".apk") || strings.HasSuffix(base, ".apex") ||
		strings.HasSuffix(base, ".capex") || strings.HasSuffix(base, ".jar") ||
		strings.HasSuffix(base, ".vdex") || strings.HasSuffix(base, ".odex"):
		return "apk"
	case strings.HasSuffix(base, ".so") || strings.HasSuffix(base, ".ko") ||
		strings.Contains(low, "/bin/") || strings.Contains(low, "/lib/") || strings.Contains(low, "/lib64/"):
		return "native_lib"
	case strings.HasSuffix(base, ".png") || strings.HasSuffix(base, ".jpg") ||
		strings.HasSuffix(base, ".jpeg") || strings.HasSuffix(base, ".webp") ||
		strings.HasSuffix(base, ".svg") || strings.HasSuffix(base, ".ogg") ||
		strings.HasSuffix(base, ".mp3") || strings.HasSuffix(base, ".mp4") ||
		strings.HasSuffix(base, ".wav") || strings.HasSuffix(base, ".ttf") ||
		strings.HasSuffix(base, ".otf") || strings.HasSuffix(base, ".ttc") ||
		base == "bootanimation.zip":
		return "media_asset"
	default:
		return "other"
	}
}

func buildChangeHint(c *Change) string {
	var parts []string
	if c.Before != nil && c.After != nil {
		if c.Before.Kind != c.After.Kind {
			parts = append(parts, fmt.Sprintf("类型 %s→%s", c.Before.Kind, c.After.Kind))
		}
		if c.Before.Kind == "symlink" && c.After.Kind == "symlink" && c.Before.Target != c.After.Target {
			parts = append(parts, fmt.Sprintf("链接 %s → %s", c.Before.Target, c.After.Target))
		}
		if c.Before.Filesystem != c.After.Filesystem && (c.Before.Filesystem != "" || c.After.Filesystem != "") {
			parts = append(parts, fmt.Sprintf("FS %s→%s", c.Before.Filesystem, c.After.Filesystem))
		}
		if c.Before.Format != c.After.Format && (c.Before.Format != "" || c.After.Format != "") {
			parts = append(parts, fmt.Sprintf("格式 %s→%s", c.Before.Format, c.After.Format))
		}
		if c.Before.AVB != c.After.AVB {
			parts = append(parts, "AVB 变化")
		}
		if c.DeltaBytes != 0 {
			parts = append(parts, formatSignedDelta(c.DeltaBytes))
		} else if c.Before.Kind == "file" && c.After.Kind == "file" && c.Before.SHA256 != c.After.SHA256 {
			parts = append(parts, "同大小内容已改")
		}
	} else if c.After != nil {
		if c.After.Kind == "symlink" {
			parts = append(parts, "新增链接 → "+c.After.Target)
		} else {
			parts = append(parts, fmt.Sprintf("新增 %s", formatSignedDelta(c.After.Bytes)))
		}
	} else if c.Before != nil {
		if c.Before.Kind == "symlink" {
			parts = append(parts, "删除链接")
		} else {
			parts = append(parts, fmt.Sprintf("删除 %s", formatSignedDelta(-c.Before.Bytes)))
		}
	}
	return strings.Join(parts, " · ")
}

func formatSignedDelta(delta int64) string {
	sign := "+"
	abs := delta
	if delta < 0 {
		sign = "-"
		abs = -delta
	}
	switch {
	case abs >= 1<<20:
		return fmt.Sprintf("%s%.2f MiB", sign, float64(abs)/float64(1<<20))
	case abs >= 1<<10:
		return fmt.Sprintf("%s%.1f KiB", sign, float64(abs)/float64(1<<10))
	default:
		return fmt.Sprintf("%s%d B", sign, abs)
	}
}

// InspectFileDiff reads left and right versions of relPath (in directory or archive mode)
// and computes exact key-level prop diffs or line-level unified text diffs.
func InspectFileDiff(ctx context.Context, mode, left, right, relPath string) (FileContentDiff, error) {
	rel := strings.TrimSpace(filepath.ToSlash(relPath))
	if rel == "" || strings.Contains(rel, "..") {
		return FileContentDiff{}, apperr.New(apperr.CodeInvalidPath, "对比文件相对路径无效。", relPath)
	}
	cat := ClassifyCategory(rel, nil, nil)
	out := FileContentDiff{Path: rel, Category: cat}

	var leftData, rightData []byte
	var leftExists, rightExists bool
	var leftLink, rightLink string
	var leftSize, rightSize int64
	var err error

	switch mode {
	case "directory":
		leftData, leftExists, leftLink, leftSize, err = readDirTarget(left, rel)
		if err != nil {
			return FileContentDiff{}, err
		}
		rightData, rightExists, rightLink, rightSize, err = readDirTarget(right, rel)
		if err != nil {
			return FileContentDiff{}, err
		}
	case "archive":
		leftData, leftExists, leftSize, err = readArchiveTarget(ctx, left, rel)
		if err != nil {
			return FileContentDiff{}, err
		}
		rightData, rightExists, rightSize, err = readArchiveTarget(ctx, right, rel)
		if err != nil {
			return FileContentDiff{}, err
		}
	default:
		return FileContentDiff{}, apperr.New(apperr.CodeInvalidPath, "不支持的对比模式。", mode)
	}

	out.BeforeBytes = leftSize
	out.AfterBytes = rightSize

	if leftLink != "" || rightLink != "" {
		out.Kind = "symlink"
		out.Summary = fmt.Sprintf("符号链接：%q → %q", leftLink, rightLink)
		return out, nil
	}
	if !leftExists && !rightExists {
		return FileContentDiff{}, apperr.New(apperr.CodeFileNotFound, "两侧均未找到该相对路径文件。", rel)
	}

	if leftSize > maxTextDiffBytes || rightSize > maxTextDiffBytes {
		out.Kind = "binary"
		out.Summary = fmt.Sprintf("文件较大（基准 %d B，对照 %d B，差值 %s），跳过全文行级对比。", leftSize, rightSize, formatSignedDelta(rightSize-leftSize))
		return out, nil
	}

	if !isTextPayload(leftData) || !isTextPayload(rightData) {
		out.Kind = "binary"
		if bytes.Equal(leftData, rightData) {
			out.Summary = "二进制文件内容完全一致。"
		} else {
			out.Summary = fmt.Sprintf("二进制文件已变更（基准 %d B → 对照 %d B，%s）。", leftSize, rightSize, formatSignedDelta(rightSize-leftSize))
		}
		return out, nil
	}

	// Prop files get structured key=value diff PLUS unified line diff!
	if cat == "prop" {
		out.Kind = "prop"
		out.PropChanges = DiffPropBytes(leftData, rightData)
	} else {
		out.Kind = "text"
	}

	lines, added, removed, truncated, note := ComputeUnifiedDiff(string(leftData), string(rightData), 3, maxDiffLinesOut)
	out.Lines = lines
	out.AddedLines = added
	out.RemovedLines = removed
	out.Truncated = truncated
	out.Note = note

	if out.Kind == "prop" {
		out.Summary = fmt.Sprintf("Prop 属性变更 %d 项（文本 +%d / -%d 行）", len(out.PropChanges), added, removed)
	} else if added == 0 && removed == 0 {
		out.Summary = "文本内容无行级差异（可能仅换行符不同）。"
	} else {
		out.Summary = fmt.Sprintf("文本变更：新增 %d 行，删除 %d 行", added, removed)
	}
	return out, nil
}

func readDirTarget(dirRoot, rel string) (data []byte, exists bool, symlinkTarget string, size int64, err error) {
	root, err := os.OpenRoot(dirRoot)
	if err != nil {
		return nil, false, "", 0, apperr.Wrap(apperr.CodeInvalidPath, "无法打开对比目录。", dirRoot, err)
	}
	defer root.Close()
	local := filepath.FromSlash(strings.TrimPrefix(rel, "/"))
	info, err := root.Lstat(local)
	if os.IsNotExist(err) {
		return nil, false, "", 0, nil
	}
	if err != nil {
		return nil, false, "", 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t, rErr := root.Readlink(local)
		return nil, true, t, 0, rErr
	}
	if !info.Mode().IsRegular() {
		return nil, true, "", info.Size(), nil
	}
	size = info.Size()
	if size > maxTextDiffBytes {
		return nil, true, "", size, nil
	}
	f, err := root.Open(local)
	if err != nil {
		return nil, false, "", 0, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxTextDiffBytes+1))
	return raw, true, "", size, err
}

func readArchiveTarget(ctx context.Context, archivePath, rel string) (data []byte, exists bool, size int64, err error) {
	want := strings.TrimPrefix(path.Clean("/"+rel), "/")
	lowPath := strings.ToLower(archivePath)

	matchMember := func(member string) bool {
		cleanM := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(member, "\\", "/")), "/")
		if cleanM == want {
			return true
		}
		// Match stripped top-level archive folder (e.g. "rom_dir/flash_all.bat" vs "flash_all.bat").
		if idx := strings.IndexByte(cleanM, '/'); idx >= 0 && cleanM[idx+1:] == want {
			return true
		}
		return false
	}

	if strings.HasSuffix(lowPath, ".zip") {
		zr, zErr := zip.OpenReader(archivePath)
		if zErr != nil {
			return nil, false, 0, zErr
		}
		defer zr.Close()
		for _, zf := range zr.File {
			if zf.FileInfo().IsDir() || !matchMember(zf.Name) {
				continue
			}
			sz := int64(zf.UncompressedSize64)
			if sz > maxTextDiffBytes {
				return nil, true, sz, nil
			}
			rc, oErr := zf.Open()
			if oErr != nil {
				return nil, false, 0, oErr
			}
			raw, rErr := io.ReadAll(io.LimitReader(rc, maxTextDiffBytes+1))
			_ = rc.Close()
			return raw, true, sz, rErr
		}
		return nil, false, 0, nil
	}

	// .tgz / .tar.gz
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, false, 0, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, false, 0, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	const maxDiffTarEntries = 100_000
	entryCount := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, 0, err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, 0, err
		}
		entryCount++
		if entryCount > maxDiffTarEntries {
			return nil, false, 0, apperr.New(apperr.CodeCorruptedInput, "对比 tar 归档条目数超过安全上限（100000）。", archivePath)
		}
		if hdr.Typeflag == tar.TypeGNUSparse || hdr.Typeflag == 'S' {
			return nil, false, 0, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的 tar 成员。", hdr.Name)
		}
		for k := range hdr.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse.") {
				return nil, false, 0, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的 tar 成员。", hdr.Name)
			}
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if !matchMember(hdr.Name) {
			continue
		}
		if hdr.Size > maxTextDiffBytes {
			return nil, true, hdr.Size, nil
		}
		raw, rErr := io.ReadAll(io.LimitReader(tr, maxTextDiffBytes+1))
		return raw, true, hdr.Size, rErr
	}
	return nil, false, 0, nil
}

func isTextPayload(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	return utf8.Valid(sample)
}

// ParsePropMap parses key=value lines from a .prop payload (ignoring blank/comment lines).
func ParsePropMap(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if key != "" {
			out[key] = strings.TrimSpace(v)
		}
	}
	return out
}

// DiffPropBytes compares two .prop payloads and returns sorted key-level additions, removals, and modifications.
func DiffPropBytes(leftRaw, rightRaw []byte) []PropKeyChange {
	a := ParsePropMap(leftRaw)
	b := ParsePropMap(rightRaw)
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var changes []PropKeyChange
	for _, k := range keys {
		va, oka := a[k]
		vb, okb := b[k]
		switch {
		case !oka && okb:
			changes = append(changes, PropKeyChange{Key: k, Status: "added", After: vb})
		case oka && !okb:
			changes = append(changes, PropKeyChange{Key: k, Status: "removed", Before: va})
		case va != vb:
			changes = append(changes, PropKeyChange{Key: k, Status: "modified", Before: va, After: vb})
		}
	}
	return changes
}

// ComputeUnifiedDiff produces clean unified diff hunks with context lines between two text strings.
func ComputeUnifiedDiff(beforeText, afterText string, contextLines, maxOut int) (lines []DiffLine, added, removed int, truncated bool, note string) {
	a := splitNormalizedLines(beforeText)
	b := splitNormalizedLines(afterText)

	// Fast trim common prefix and suffix to shrink DP matrix dramatically.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	midA := a[prefix : len(a)-suffix]
	midB := b[prefix : len(b)-suffix]
	if len(midA) == 0 && len(midB) == 0 {
		return nil, 0, 0, false, ""
	}

	type rawOp struct {
		op   string
		oldL int
		newL int
		text string
	}
	var ops []rawOp

	// Add leading context up to contextLines before prefix boundary.
	leadStart := max(0, prefix-contextLines)
	for i := leadStart; i < prefix; i++ {
		ops = append(ops, rawOp{op: "ctx", oldL: i + 1, newL: i + 1, text: a[i]})
	}

	if len(midA)*len(midB) <= maxDiffInputLine*maxDiffInputLine && len(midA) <= maxDiffInputLine && len(midB) <= maxDiffInputLine {
		// Exact LCS dynamic programming on trimmed middle slice.
		n, m := len(midA), len(midB)
		dp := make([][]int, n+1)
		for i := range dp {
			dp[i] = make([]int, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if midA[i] == midB[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < n && j < m {
			if midA[i] == midB[j] {
				ops = append(ops, rawOp{op: "ctx", oldL: prefix + i + 1, newL: prefix + j + 1, text: midA[i]})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, rawOp{op: "del", oldL: prefix + i + 1, text: midA[i]})
				removed++
				i++
			} else {
				ops = append(ops, rawOp{op: "add", newL: prefix + j + 1, text: midB[j]})
				added++
				j++
			}
		}
		for i < n {
			ops = append(ops, rawOp{op: "del", oldL: prefix + i + 1, text: midA[i]})
			removed++
			i++
		}
		for j < m {
			ops = append(ops, rawOp{op: "add", newL: prefix + j + 1, text: midB[j]})
			added++
			j++
		}
	} else {
		// Fallback for giant >4000-line diffs: emit compact removed/added summary window.
		note = fmt.Sprintf("改动区间过大（%d 行 → %d 行），已切换为摘要片段展示。", len(midA), len(midB))
		for i := 0; i < len(midA); i++ {
			removed++
			if i < maxOut/2 {
				ops = append(ops, rawOp{op: "del", oldL: prefix + i + 1, text: midA[i]})
			} else {
				truncated = true
			}
		}
		for j := 0; j < len(midB); j++ {
			added++
			if j < maxOut/2 {
				ops = append(ops, rawOp{op: "add", newL: prefix + j + 1, text: midB[j]})
			} else {
				truncated = true
			}
		}
	}

	// Trailing context after middle slice.
	trailEnd := min(suffix, contextLines)
	for k := 0; k < trailEnd; k++ {
		oldIdx := len(a) - suffix + k
		newIdx := len(b) - suffix + k
		ops = append(ops, rawOp{op: "ctx", oldL: oldIdx + 1, newL: newIdx + 1, text: a[oldIdx]})
	}

	// Group into hunks keeping only `contextLines` around actual add/del operations.
	keep := make([]bool, len(ops))
	for idx, op := range ops {
		if op.op != "ctx" {
			lo := max(0, idx-contextLines)
			hi := min(len(ops)-1, idx+contextLines)
			for k := lo; k <= hi; k++ {
				keep[k] = true
			}
		}
	}

	inHunk := false
	for idx, op := range ops {
		if !keep[idx] {
			inHunk = false
			continue
		}
		if !inHunk {
			inHunk = true
			if len(lines) < maxOut {
				lines = append(lines, DiffLine{
					Op:   "hunk",
					Text: fmt.Sprintf("@@ 基准第 %d 行 · 对照第 %d 行 @@", max(1, op.oldL), max(1, op.newL)),
				})
			}
		}
		if len(lines) >= maxOut {
			truncated = true
			break
		}
		lines = append(lines, DiffLine{
			Op:      op.op,
			OldLine: op.oldL,
			NewLine: op.newL,
			Text:    op.text,
		})
	}
	return lines, added, removed, truncated, note
}

func splitNormalizedLines(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}
