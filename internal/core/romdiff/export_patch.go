package romdiff

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// ModuleExportResult reports the generated lossless Magisk/KSU/APatch module ZIP from diff selections.
type ModuleExportResult struct {
	ZipPath      string   `json:"zipPath"`
	OutputDir    string   `json:"outputDir"`
	ZipBytes     int64    `json:"zipBytes"`
	ZipSHA256    string   `json:"zipSha256"`
	OverlayFiles int      `json:"overlayFiles"`
	PropCount    int      `json:"propCount"`
	SkippedPaths []string `json:"skippedPaths,omitempty"`
	Summary      string   `json:"summary"`
}

// PortingRuleExportItem represents one generated file patch rule for the Porting Kanban Board.
type PortingRuleExportItem struct {
	Op        string `json:"op"` // copy_from_donor | delete_file
	TargetRel string `json:"targetRel"`
}

// PortingPropRuleItem represents one prop key=value decision exported from a diff.
type PortingPropRuleItem struct {
	Key        string `json:"key"`
	Value      string `json:"value"`
	Status     string `json:"status"` // added | modified | removed
	SourceFile string `json:"sourceFile"`
}

// PortingRuleBundle aggregates file patch rules and prop changes generated from a dual-package diff.
type PortingRuleBundle struct {
	FileRules []PortingRuleExportItem `json:"fileRules"`
	PropRules []PortingPropRuleItem   `json:"propRules"`
	Summary   string                  `json:"summary"`
}

// mapRelPathToModuleDest maps a worktree/archive relative path into a standard Magisk/KSU module destination.
func mapRelPathToModuleDest(relPath string) string {
	clean := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(relPath))), "/")
	clean = strings.TrimPrefix(clean, "./")
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") {
		return ""
	}
	parts := strings.SplitN(clean, "/", 2)
	top := strings.ToLower(parts[0])
	switch top {
	case "system":
		return clean
	case "vendor", "product", "system_ext", "odm", "my_product", "my_stock", "my_heytap", "my_region", "mi_ext":
		return "system/" + clean
	default:
		return "system/" + clean
	}
}

func isReservedDiffModuleDest(dest string) bool {
	low := strings.ToLower(strings.TrimPrefix(dest, "/"))
	return low == "module.prop" || low == "system.prop" || low == "customize.sh" || strings.HasPrefix(low, "meta-inf/")
}

// ExportDiffToModuleZIP packages selected changed files (streamed at full size from `right`) and changed `.prop` keys
// into a ready-to-flash lossless Magisk / KernelSU / APatch module ZIP (A1).
func ExportDiffToModuleZIP(
	ctx context.Context,
	mode, left, right string,
	selectedPaths []string,
	outputDir, moduleName string,
) (ModuleExportResult, error) {
	if len(selectedPaths) == 0 {
		return ModuleExportResult{}, apperr.New(apperr.CodeInvalidPath, "请至少勾选一项差异文件后再导出无损模块 ZIP。", "")
	}
	if strings.TrimSpace(outputDir) == "" {
		return ModuleExportResult{}, apperr.New(apperr.CodeInvalidPath, "导出模块需要指定输出目录。", "")
	}
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return ModuleExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建模块输出目录。", outputDir, err)
	}
	if strings.TrimSpace(moduleName) == "" {
		moduleName = "OmniForge 差异补丁模块"
	}

	modID := "omniforge_diff_" + time.Now().Format("20060102_150405")
	desiredZip := filepath.Join(outputDir, modID+".zip")
	f, outZip, _, err := sysinfo.ReserveUniqueFile(desiredZip, 0o644)
	if err != nil {
		return ModuleExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建模块 ZIP 文件。", desiredZip, err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = f.Close()
			_ = os.Remove(outZip)
		}
	}()

	hasher := sha256.New()
	mw := io.MultiWriter(f, hasher)
	zw := zip.NewWriter(mw)

	propLines := make(map[string]string)
	var skipped []string
	var wantedFiles []string
	seenRel := make(map[string]bool)

	for _, rawRel := range selectedPaths {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			return ModuleExportResult{}, err
		}
		rel := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(rawRel))), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "..") || seenRel[rel] {
			continue
		}
		seenRel[rel] = true

		cat := ClassifyCategory(rel, nil, nil)
		if cat == "prop" {
			diff, dErr := InspectFileDiff(ctx, mode, left, right, rel)
			if dErr == nil && len(diff.PropChanges) > 0 {
				addedOrMod := 0
				removedOnly := 0
				for _, pc := range diff.PropChanges {
					if pc.Status == "added" || pc.Status == "modified" {
						propLines[pc.Key] = pc.After
						addedOrMod++
					} else if pc.Status == "removed" {
						removedOnly++
					}
				}
				if addedOrMod == 0 && removedOnly > 0 {
					skipped = append(skipped, fmt.Sprintf("%s（含 %d 条仅删除 Prop，无损 system.prop 仅支持覆盖/新增，无法删除属性）", rel, removedOnly))
				}
				continue
			}
		}
		if cat == "partition" {
			skipped = append(skipped, rel+"（分区镜像不适合放入无损模块）")
			continue
		}
		wantedFiles = append(wantedFiles, rel)
	}

	overlayFiles := 0
	if len(wantedFiles) > 0 {
		var copied int
		var fileSkipped []string
		if mode == "directory" {
			copied, fileSkipped, err = streamDirFilesToZip(ctx, right, wantedFiles, zw)
		} else {
			copied, fileSkipped, err = streamArchiveFilesToZip(ctx, right, wantedFiles, zw)
		}
		if err != nil {
			_ = zw.Close()
			return ModuleExportResult{}, err
		}
		overlayFiles += copied
		skipped = append(skipped, fileSkipped...)
	}

	if overlayFiles == 0 && len(propLines) == 0 {
		_ = zw.Close()
		return ModuleExportResult{}, apperr.New(apperr.CodeInvalidPath, "所选条目中没有可打包的常规文件或 Prop 变更（纯删除项、符号链接或分区镜像已跳过）。", "")
	}

	// Write standard Magisk / KernelSU / APatch installer metadata (matching sysmodule.BuildUniversalModuleZIP)
	modProp := fmt.Sprintf("id=%s\nname=%s\nversion=v1.0\nversionCode=1\nauthor=OmniForge\ndescription=Generated from OmniForge Dual-Package Deep Diff (%d files, %d props)\n",
		modID, strings.ReplaceAll(moduleName, "\n", " "), overlayFiles, len(propLines))
	updateBinary := "#!/sbin/sh\n" +
		"# Standard Magisk / KernelSU / APatch module installer\n" +
		"OUTFD=$2\n" +
		"ZIPFILE=$3\n" +
		"mount /data 2>/dev/null\n" +
		"[ -f /data/adb/magisk/util_functions.sh ] && . /data/adb/magisk/util_functions.sh && install_module && exit 0\n" +
		"echo \"Please install via Magisk / KernelSU / APatch Manager\" >&2\n" +
		"exit 1\n"
	customizeSh := "# Generated by OmniForge Dual-Package Deep Diff Module Exporter\nui_print \"- Installing OmniForge Diff Patch Module\"\n"

	metaFiles := []struct {
		name string
		body string
	}{
		{"module.prop", modProp},
		{"META-INF/com/google/android/update-binary", updateBinary},
		{"META-INF/com/google/android/updater-script", "#MAGISK\n"},
		{"customize.sh", customizeSh},
	}
	for _, mf := range metaFiles {
		w, wErr := zw.Create(mf.name)
		if wErr != nil {
			_ = zw.Close()
			return ModuleExportResult{}, wErr
		}
		if _, wErr = w.Write([]byte(mf.body)); wErr != nil {
			_ = zw.Close()
			return ModuleExportResult{}, wErr
		}
	}

	if len(propLines) > 0 {
		keys := make([]string, 0, len(propLines))
		for k := range propLines {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var sb strings.Builder
		sb.WriteString("# Generated by OmniForge Dual-Package Deep Diff\n")
		for _, k := range keys {
			fmt.Fprintf(&sb, "%s=%s\n", k, propLines[k])
		}
		w, wErr := zw.Create("system.prop")
		if wErr != nil {
			_ = zw.Close()
			return ModuleExportResult{}, wErr
		}
		if _, wErr = w.Write([]byte(sb.String())); wErr != nil {
			_ = zw.Close()
			return ModuleExportResult{}, wErr
		}
	}

	if err := zw.Close(); err != nil {
		return ModuleExportResult{}, err
	}
	if err := f.Close(); err != nil {
		return ModuleExportResult{}, err
	}
	cleanup = false

	info, sErr := os.Stat(outZip)
	if sErr != nil {
		return ModuleExportResult{}, sErr
	}

	return ModuleExportResult{
		ZipPath:      outZip,
		OutputDir:    filepath.Dir(outZip),
		ZipBytes:     info.Size(),
		ZipSHA256:    hex.EncodeToString(hasher.Sum(nil)),
		OverlayFiles: overlayFiles,
		PropCount:    len(propLines),
		SkippedPaths: skipped,
		Summary:      fmt.Sprintf("已从对比差异导出无损模块 ZIP（%d 个完整文件覆盖，%d 条 system.prop）", overlayFiles, len(propLines)),
	}, nil
}

func streamDirFilesToZip(ctx context.Context, dirRoot string, rels []string, zw *zip.Writer) (int, []string, error) {
	absRoot, err := filepath.Abs(filepath.Clean(dirRoot))
	if err != nil {
		return 0, nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析对照目录路径。", dirRoot, err)
	}
	root, err := os.OpenRoot(absRoot)
	if err != nil {
		return 0, nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开对照目录。", absRoot, err)
	}
	defer root.Close()

	seenDest := make(map[string]bool)
	var skipped []string
	copied := 0
	for _, rel := range rels {
		if err := ctx.Err(); err != nil {
			return copied, skipped, err
		}
		nativeRel := filepath.FromSlash(rel)
		info, lErr := root.Lstat(nativeRel)
		if lErr != nil {
			skipped = append(skipped, rel+"（对照侧不存在或为已删除项）")
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			skipped = append(skipped, rel+"（仅支持普通文件，已跳过符号链接或目录）")
			continue
		}
		dest := mapRelPathToModuleDest(rel)
		if dest == "" || isReservedDiffModuleDest(dest) || seenDest[dest] {
			skipped = append(skipped, rel+"（模块目标路径无效或重复）")
			continue
		}
		seenDest[dest] = true

		rf, oErr := root.Open(nativeRel)
		if oErr != nil {
			return copied, skipped, oErr
		}
		w, wErr := zw.Create(dest)
		if wErr != nil {
			_ = rf.Close()
			return copied, skipped, wErr
		}
		_, cErr := io.Copy(w, rf)
		_ = rf.Close()
		if cErr != nil {
			return copied, skipped, cErr
		}
		copied++
	}
	return copied, skipped, nil
}

func normalizeArchiveEntry(name string) string {
	clean := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(name))), "/")
	clean = strings.TrimPrefix(clean, "./")
	if clean == "." || strings.HasPrefix(clean, "..") {
		return ""
	}
	return clean
}

// Streaming size caps for archive extraction in diff patch module export (matching fastboot/odin).
// Overridable in tests.
var (
	maxDiffPatchMemberBytes int64 = 64 << 30  // 64 GiB per archive member
	maxDiffPatchTotalBytes  int64 = 128 << 30 // 128 GiB cumulative across all exported members
)

func copyBoundedPatchMember(dst io.Writer, src io.Reader, name string, totalCopied *int64) error {
	memberCap := maxDiffPatchMemberBytes
	if memberCap <= 0 {
		memberCap = 64 << 30
	}
	totalCap := maxDiffPatchTotalBytes
	if totalCap <= 0 {
		totalCap = 128 << 30
	}
	remTotal := totalCap - *totalCopied
	if remTotal < 0 {
		remTotal = 0
	}
	limit := memberCap
	if remTotal < limit {
		limit = remTotal
	}
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if n > memberCap {
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("归档成员 %s 实际解压体积超过单文件安全上限（%d 字节），已中止导出。", name, memberCap), name)
	}
	if *totalCopied > totalCap-n {
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("归档累计导出体积超过安全上限（%d 字节），已中止导出。", totalCap), name)
	}
	*totalCopied += n
	return nil
}

func streamArchiveFilesToZip(ctx context.Context, archivePath string, rels []string, zw *zip.Writer) (int, []string, error) {
	wanted := make(map[string]bool, len(rels))
	for _, r := range rels {
		wanted[r] = true
	}
	found := make(map[string]bool, len(rels))
	seenDest := make(map[string]bool, len(rels))
	var skipped []string
	copied := 0
	var totalCopied int64

	low := strings.ToLower(archivePath)
	if strings.HasSuffix(low, ".zip") {
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return 0, nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开对照 ZIP 归档。", archivePath, err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			if err := ctx.Err(); err != nil {
				return copied, skipped, err
			}
			norm := normalizeArchiveEntry(f.Name)
			if !wanted[norm] {
				continue
			}
			found[norm] = true
			if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
				skipped = append(skipped, norm+"（仅支持普通文件，已跳过符号链接或目录）")
				continue
			}
			if maxDiffPatchMemberBytes > 0 && f.UncompressedSize64 > uint64(maxDiffPatchMemberBytes) {
				return copied, skipped, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("ZIP 成员 %s 声明体积超出单文件安全上限。", norm), norm)
			}
			dest := mapRelPathToModuleDest(norm)
			if dest == "" || isReservedDiffModuleDest(dest) || seenDest[dest] {
				skipped = append(skipped, norm+"（模块目标路径无效或重复）")
				continue
			}
			seenDest[dest] = true
			rc, oErr := f.Open()
			if oErr != nil {
				return copied, skipped, oErr
			}
			w, wErr := zw.Create(dest)
			if wErr != nil {
				_ = rc.Close()
				return copied, skipped, wErr
			}
			cErr := copyBoundedPatchMember(w, rc, norm, &totalCopied)
			_ = rc.Close()
			if cErr != nil {
				return copied, skipped, cErr
			}
			copied++
		}
	} else {
		af, err := os.Open(archivePath)
		if err != nil {
			return 0, nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开对照压缩包。", archivePath, err)
		}
		defer af.Close()
		gz, err := gzip.NewReader(af)
		if err != nil {
			return 0, nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法解压对照 tar.gz 压缩包。", archivePath, err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		const maxPatchTarEntries = 100_000
		entryCount := 0
		for {
			if err := ctx.Err(); err != nil {
				return copied, skipped, err
			}
			hdr, nErr := tr.Next()
			if nErr == io.EOF {
				break
			}
			if nErr != nil {
				return copied, skipped, nErr
			}
			entryCount++
			if entryCount > maxPatchTarEntries {
				return copied, skipped, apperr.New(apperr.CodeCorruptedInput, "归档 tar 条目数超过安全上限（100000）。", archivePath)
			}
			if hdr.Typeflag == tar.TypeGNUSparse || hdr.Typeflag == 'S' {
				return copied, skipped, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的 tar 成员。", hdr.Name)
			}
			for k := range hdr.PAXRecords {
				if strings.HasPrefix(k, "GNU.sparse.") {
					return copied, skipped, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的 tar 成员。", hdr.Name)
				}
			}
			norm := normalizeArchiveEntry(hdr.Name)
			if !wanted[norm] {
				continue
			}
			found[norm] = true
			if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
				skipped = append(skipped, norm+"（仅支持普通文件，已跳过符号链接或目录）")
				continue
			}
			if hdr.Size < 0 || (maxDiffPatchMemberBytes > 0 && hdr.Size > maxDiffPatchMemberBytes) {
				return copied, skipped, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("tar 成员 %s 声明体积异常或超过单文件安全上限。", norm), norm)
			}
			dest := mapRelPathToModuleDest(norm)
			if dest == "" || isReservedDiffModuleDest(dest) || seenDest[dest] {
				skipped = append(skipped, norm+"（模块目标路径无效或重复）")
				continue
			}
			seenDest[dest] = true
			w, wErr := zw.Create(dest)
			if wErr != nil {
				return copied, skipped, wErr
			}
			if cErr := copyBoundedPatchMember(w, tr, norm, &totalCopied); cErr != nil {
				return copied, skipped, cErr
			}
			copied++
			if len(found) == len(wanted) {
				break
			}
		}
	}

	for _, r := range rels {
		if !found[r] {
			skipped = append(skipped, r+"（对照侧不存在或为已删除项）")
		}
	}
	return copied, skipped, nil
}

func indexArchiveExistingEntries(ctx context.Context, archivePath string, wanted map[string]bool) (map[string]bool, error) {
	exists := make(map[string]bool, len(wanted))
	if len(wanted) == 0 {
		return exists, nil
	}
	low := strings.ToLower(archivePath)
	if strings.HasSuffix(low, ".zip") {
		zr, err := zip.OpenReader(archivePath)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		for _, f := range zr.File {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			norm := normalizeArchiveEntry(f.Name)
			if wanted[norm] {
				exists[norm] = true
			}
		}
		return exists, nil
	}
	af, err := os.Open(archivePath)
	if err != nil {
		return nil, err
	}
	defer af.Close()
	gz, err := gzip.NewReader(af)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	const maxPatchTarEntries2 = 100_000
	entryCount2 := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, nErr := tr.Next()
		if nErr == io.EOF {
			break
		}
		if nErr != nil {
			return nil, nErr
		}
		entryCount2++
		if entryCount2 > maxPatchTarEntries2 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "归档 tar 条目数超过安全上限（100000）。", archivePath)
		}
		if hdr.Typeflag == tar.TypeGNUSparse || hdr.Typeflag == 'S' {
			return nil, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的 tar 成员。", hdr.Name)
		}
		for k := range hdr.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse.") {
				return nil, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的 tar 成员。", hdr.Name)
			}
		}
		norm := normalizeArchiveEntry(hdr.Name)
		if wanted[norm] {
			exists[norm] = true
			if len(exists) == len(wanted) {
				break
			}
		}
	}
	return exists, nil
}

// BuildPortingRulesFromDiff converts selected diff paths into Porting Kanban file patch & prop rules (A1).
func BuildPortingRulesFromDiff(
	ctx context.Context,
	mode, left, right string,
	selectedPaths []string,
) (PortingRuleBundle, error) {
	if len(selectedPaths) == 0 {
		return PortingRuleBundle{}, apperr.New(apperr.CodeInvalidPath, "请至少勾选一项差异后再生成移植补丁规则。", "")
	}
	bundle := PortingRuleBundle{
		FileRules: []PortingRuleExportItem{},
		PropRules: []PortingPropRuleItem{},
	}

	var fileCandidates []string
	wantedArchive := make(map[string]bool)
	seen := make(map[string]bool)

	for _, rawRel := range selectedPaths {
		if err := ctx.Err(); err != nil {
			return PortingRuleBundle{}, err
		}
		rel := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(rawRel))), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "..") || seen[rel] {
			continue
		}
		seen[rel] = true
		cat := ClassifyCategory(rel, nil, nil)
		if cat == "partition" {
			continue
		}
		if cat == "prop" {
			if diff, err := InspectFileDiff(ctx, mode, left, right, rel); err == nil && len(diff.PropChanges) > 0 {
				for _, pc := range diff.PropChanges {
					bundle.PropRules = append(bundle.PropRules, PortingPropRuleItem{
						Key:        pc.Key,
						Value:      pc.After,
						Status:     pc.Status,
						SourceFile: rel,
					})
				}
				continue
			}
		}
		fileCandidates = append(fileCandidates, rel)
		wantedArchive[rel] = true
	}

	if len(fileCandidates) > 0 {
		if mode == "directory" {
			absRight, err := filepath.Abs(filepath.Clean(right))
			if err != nil {
				return PortingRuleBundle{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析对照目录路径。", right, err)
			}
			root, err := os.OpenRoot(absRight)
			if err != nil {
				return PortingRuleBundle{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开对照目录。", absRight, err)
			}
			defer root.Close()
			for _, rel := range fileCandidates {
				_, lErr := root.Lstat(filepath.FromSlash(rel))
				if lErr == nil {
					bundle.FileRules = append(bundle.FileRules, PortingRuleExportItem{Op: "copy_from_donor", TargetRel: rel})
				} else if os.IsNotExist(lErr) {
					bundle.FileRules = append(bundle.FileRules, PortingRuleExportItem{Op: "delete_file", TargetRel: rel})
				} else {
					return PortingRuleBundle{}, apperr.Wrap(apperr.CodeInvalidPath, "无法检查对照目录中的文件状态。", rel, lErr)
				}
			}
		} else {
			existsMap, err := indexArchiveExistingEntries(ctx, right, wantedArchive)
			if err != nil {
				return PortingRuleBundle{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法读取对照归档以判定新增/删除状态。", right, err)
			}
			for _, rel := range fileCandidates {
				op := "copy_from_donor"
				if !existsMap[rel] {
					op = "delete_file"
				}
				bundle.FileRules = append(bundle.FileRules, PortingRuleExportItem{Op: op, TargetRel: rel})
			}
		}
	}

	bundle.Summary = fmt.Sprintf("已生成 %d 条文件补丁规则与 %d 条 Prop 变更规则", len(bundle.FileRules), len(bundle.PropRules))
	return bundle, nil
}
