package imgengine

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
)

// ExternalWorkTreeChange describes a file changed externally outside OmniForge tools (B3).
type ExternalWorkTreeChange struct {
	RelPath     string `json:"relPath"`
	Status      string `json:"status"` // added | removed | missing_context
	SizeBytes   int64  `json:"sizeBytes"`
	HasFsConfig bool   `json:"hasFsConfig"`
	HasSELinux  bool   `json:"hasSelinux"`
	Warning     string `json:"warning,omitempty"`
}

// ExternalWorkTreeDiffReport summarizes manual/external changes detected in an unpacked worktree (B3).
type ExternalWorkTreeDiffReport struct {
	WorkTree       string                   `json:"workTree"`
	Partition      string                   `json:"partition"`
	TotalScanned   int                      `json:"totalScanned"`
	AddedCount     int                      `json:"addedCount"`
	RemovedCount   int                      `json:"removedCount"`
	UnlabeledCount int                      `json:"unlabeledCount"`
	Items          []ExternalWorkTreeChange `json:"items"`
	Summary        string                   `json:"summary"`
}

// DiffWorkTreeExternal scans an unpacked partition worktree against its saved fsctx bundle (B3)
// to detect externally added/deleted files and missing fs_config/SELinux labels.
func DiffWorkTreeExternal(workTree, contextDir string) (ExternalWorkTreeDiffReport, error) {
	if strings.TrimSpace(workTree) == "" {
		return ExternalWorkTreeDiffReport{}, apperr.New(apperr.CodeInvalidPath, "请先指定已解包分区工作树目录。", "")
	}
	if st, err := os.Stat(workTree); err != nil || !st.IsDir() {
		return ExternalWorkTreeDiffReport{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的已解包分区工作树目录。", workTree, err)
	}
	bundle, err := fsctx.Load(contextDir)
	if err != nil {
		return ExternalWorkTreeDiffReport{}, err
	}
	part := bundle.Meta.PartitionName
	baselineSet := make(map[string]bool, len(bundle.Meta.BaselineNodes)+len(bundle.FsConfig))
	for _, b := range bundle.Meta.BaselineNodes {
		n := strings.Trim(filepath.ToSlash(strings.TrimSpace(b)), "/")
		if n != "" && n != "." {
			baselineSet[n] = true
		}
	}
	if len(baselineSet) == 0 {
		for k := range bundle.FsConfig {
			n := strings.Trim(filepath.ToSlash(strings.TrimSpace(k)), "/")
			if n != "" {
				baselineSet[n] = true
			}
		}
	}

	present := make(map[string]int64)
	err = filepath.WalkDir(workTree, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || p == workTree {
			return nil
		}
		rel, rErr := filepath.Rel(workTree, p)
		if rErr != nil {
			return nil
		}
		hostRelPosix := strings.Trim(filepath.ToSlash(rel), "/")
		if hostRelPosix == "" || hostRelPosix == "." {
			return nil
		}
		// Restore Windows NTFS-escaped filenames back to original POSIX paths (matching fsctx.ReconcileWithTree)
		norm := strings.Trim(bundle.OrigPath(hostRelPosix), "/")
		if norm == "" {
			return nil
		}
		var sz int64
		if info, iErr := d.Info(); iErr == nil && !d.IsDir() {
			sz = info.Size()
		}
		present[norm] = sz
		return nil
	})
	if err != nil {
		return ExternalWorkTreeDiffReport{}, apperr.Wrap(apperr.CodeInvalidPath, "扫描分区工作树失败。", workTree, err)
	}

	rep := ExternalWorkTreeDiffReport{
		WorkTree:     workTree,
		Partition:    part,
		TotalScanned: len(present),
		Items:        []ExternalWorkTreeChange{},
	}

	for norm, sz := range present {
		_, hasFC := bundle.FsConfig[norm]
		seLabel, _ := bundle.LookupSELinuxLabel(norm)
		hasSE := seLabel != ""
		if !baselineSet[norm] {
			rep.AddedCount++
			warn := ""
			if !hasFC || !hasSE {
				rep.UnlabeledCount++
				warn = "新增文件缺少显式 fs_config 或 SELinux 标签（回打包将自动按父目录默认规则补齐）"
			}
			rep.Items = append(rep.Items, ExternalWorkTreeChange{
				RelPath:     norm,
				Status:      "added",
				SizeBytes:   sz,
				HasFsConfig: hasFC,
				HasSELinux:  hasSE,
				Warning:     warn,
			})
		} else if !hasFC && !hasSE {
			rep.UnlabeledCount++
			rep.Items = append(rep.Items, ExternalWorkTreeChange{
				RelPath:     norm,
				Status:      "missing_context",
				SizeBytes:   sz,
				HasFsConfig: false,
				HasSELinux:  false,
				Warning:     "缺少 fs_config 与 SELinux 标签，回打包将自动按默认规则补齐",
			})
		}
	}

	for b := range baselineSet {
		if _, ok := present[b]; !ok {
			rep.RemovedCount++
			rep.Items = append(rep.Items, ExternalWorkTreeChange{
				RelPath: b,
				Status:  "removed",
			})
		}
	}

	slices.SortFunc(rep.Items, func(a, b ExternalWorkTreeChange) int {
		if a.Status != b.Status {
			return strings.Compare(a.Status, b.Status)
		}
		return strings.Compare(a.RelPath, b.RelPath)
	})
	if len(rep.Items) > 500 {
		rep.Items = rep.Items[:500]
	}
	rep.Summary = fmt.Sprintf("共扫描 %d 节点：外部新增 %d · 外部删除 %d · 缺标签提醒 %d",
		rep.TotalScanned, rep.AddedCount, rep.RemovedCount, rep.UnlabeledCount)
	return rep, nil
}

// KernelModuleInfo describes one `.ko` kernel module discovered inside an unpacked boot/vendor_boot workdir (B4).
type KernelModuleInfo struct {
	RelPath         string `json:"relPath"`
	FileName        string `json:"fileName"`
	SizeBytes       int64  `json:"sizeBytes"`
	Vermagic        string `json:"vermagic,omitempty"`
	License         string `json:"license,omitempty"`
	Depends         string `json:"depends,omitempty"`
	VermagicMatches bool   `json:"vermagicMatches"`
	Warning         string `json:"warning,omitempty"`
}

// BootModulesReport aggregates `.ko` ELF `.modinfo` inspections (B4).
type BootModulesReport struct {
	WorkDir       string             `json:"workDir"`
	KernelBanner  string             `json:"kernelBanner,omitempty"`
	ModuleCount   int                `json:"moduleCount"`
	MismatchCount int                `json:"mismatchCount"`
	Modules       []KernelModuleInfo `json:"modules"`
	Summary       string             `json:"summary"`
}

// InspectBootKernelModules scans an unpacked boot / vendor_boot directory for `.ko` files
// and reads ELF `.modinfo` sections (`vermagic`, `license`, `depends`) (B4).
func InspectBootKernelModules(workDir, kernelBanner string) (BootModulesReport, error) {
	if strings.TrimSpace(workDir) == "" {
		return BootModulesReport{}, apperr.New(apperr.CodeInvalidPath, "请先选择已解包的 Boot / Vendor_Boot 工程目录。", "")
	}
	if st, err := os.Stat(workDir); err != nil || !st.IsDir() {
		return BootModulesReport{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的 Boot / Vendor_Boot 工程目录。", workDir, err)
	}
	rep := BootModulesReport{
		WorkDir:      workDir,
		KernelBanner: kernelBanner,
		Modules:      []KernelModuleInfo{},
	}
	kernelRelease := extractKernelReleaseToken(kernelBanner)

	err := filepath.WalkDir(workDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".ko") {
			return nil
		}
		rel, _ := filepath.Rel(workDir, p)
		var sz int64
		if info, iErr := d.Info(); iErr == nil {
			sz = info.Size()
		}
		mod := KernelModuleInfo{
			RelPath:         filepath.ToSlash(rel),
			FileName:        d.Name(),
			SizeBytes:       sz,
			VermagicMatches: true,
		}
		if ef, eErr := elf.Open(p); eErr == nil {
			if sec := ef.Section(".modinfo"); sec != nil {
				if data, dErr := sec.Data(); dErr == nil {
					for _, entry := range bytes.Split(data, []byte{0}) {
						s := string(entry)
						if k, v, ok := strings.Cut(s, "="); ok {
							switch k {
							case "vermagic":
								mod.Vermagic = strings.TrimSpace(v)
							case "license":
								mod.License = strings.TrimSpace(v)
							case "depends":
								mod.Depends = strings.TrimSpace(v)
							}
						}
					}
				}
			}
			_ = ef.Close()
		}
		vmFields := strings.Fields(mod.Vermagic)
		if kernelRelease != "" && len(vmFields) > 0 {
			modRel := vmFields[0]
			if !kernelReleasesCompatible(modRel, kernelRelease) {
				mod.VermagicMatches = false
				mod.Warning = fmt.Sprintf("vermagic (%s) 与内核版本 (%s) 不一致，加载可能失败", modRel, kernelRelease)
				rep.MismatchCount++
			}
		}
		rep.Modules = append(rep.Modules, mod)
		return nil
	})
	if err != nil {
		return BootModulesReport{}, apperr.Wrap(apperr.CodeInvalidPath, "扫描内核驱动模块失败。", workDir, err)
	}
	rep.ModuleCount = len(rep.Modules)
	if rep.ModuleCount == 0 {
		rep.Summary = "未在该目录中发现 .ko 内核驱动模块。"
	} else if kernelRelease == "" {
		rep.Summary = fmt.Sprintf("共扫描到 %d 个 .ko 内核模块（未提供内核 Banner，仅列出 vermagic 未做跨内核比对）。", rep.ModuleCount)
	} else if rep.MismatchCount > 0 {
		rep.Summary = fmt.Sprintf("共扫描到 %d 个 .ko 模块，其中 %d 个 vermagic 与内核 (%s) 不匹配！", rep.ModuleCount, rep.MismatchCount, kernelRelease)
	} else {
		rep.Summary = fmt.Sprintf("共扫描到 %d 个 .ko 内核模块，vermagic 与内核 (%s) 匹配正常。", rep.ModuleCount, kernelRelease)
	}
	return rep, nil
}

// extractKernelReleaseToken extracts the full uname -r release string (e.g. "5.15.104-android13-8-g123456")
// from a Linux kernel banner or raw release string.
func extractKernelReleaseToken(banner string) string {
	fields := strings.Fields(strings.TrimSpace(banner))
	for i, f := range fields {
		if f == "version" && i+1 < len(fields) {
			return strings.TrimSpace(fields[i+1])
		}
	}
	if len(fields) > 0 && len(fields[0]) >= 3 && fields[0][0] >= '0' && fields[0][0] <= '9' && strings.Contains(fields[0], ".") {
		return fields[0]
	}
	return ""
}

// kernelReleasesCompatible checks whether a .ko vermagic release matches a boot kernel release.
// For Android GKI kernels (e.g. 6.6.57-android15-8 vs 6.6.118-android15-8), Google guarantees
// KMI ABI compatibility within the same <major>.<minor>-android<ver>-<kmi-gen>, so patch level
// differences are valid and must NOT trigger false-positive mismatches.
func kernelReleasesCompatible(modRel, kernelRel string) bool {
	if strings.EqualFold(modRel, kernelRel) {
		return true
	}
	modBase, modRest, _ := strings.Cut(modRel, "-")
	kerBase, kerRest, _ := strings.Cut(kernelRel, "-")
	modGKI := extractAndroidKMITag(modRest)
	kerGKI := extractAndroidKMITag(kerRest)
	if modGKI != "" && kerGKI != "" {
		// Require matching major.minor AND matching androidXX[-KMI] generation.
		return majorMinorOf(modBase) == majorMinorOf(kerBase) && strings.EqualFold(modGKI, kerGKI)
	}
	if modGKI == "" && kerGKI != "" {
		// Some out-of-tree vendor .ko modules omit the -androidXX-N suffix (e.g. 6.6.57-4k-g...).
		// Accept matching major.minor when no conflicting GKI generation tag is present.
		return majorMinorOf(modBase) == majorMinorOf(kerBase)
	}
	if modBase != kerBase {
		return false
	}
	return true
}

func majorMinorOf(ver string) string {
	parts := strings.Split(ver, ".")
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return ver
}

func extractAndroidKMITag(s string) string {
	toks := strings.Split(strings.ToLower(s), "-")
	for i, tok := range toks {
		if strings.HasPrefix(tok, "android") && len(tok) > len("android") {
			// Include trailing numeric KMI generation if present (e.g. android15-8).
			if i+1 < len(toks) && len(toks[i+1]) > 0 && toks[i+1][0] >= '0' && toks[i+1][0] <= '9' {
				return tok + "-" + toks[i+1]
			}
			return tok
		}
	}
	return ""
}

// DTBOEntrySummary describes one device-tree overlay entry inside dtbo.img (B5).
type DTBOEntrySummary struct {
	Index  int    `json:"index"`
	ID     uint32 `json:"id"`
	Rev    uint32 `json:"rev"`
	Size   uint32 `json:"size"`
	Offset uint32 `json:"offset"`
}

// DTBOInspection summarizes an Android dtbo.img (dt_table_header magic 0xd7b7ab1e) (B5).
type DTBOInspection struct {
	Path          string             `json:"path"`
	FileBytes     int64              `json:"fileBytes"`
	MagicValid    bool               `json:"magicValid"`
	HeaderVersion uint32             `json:"headerVersion"`
	PageSize      uint32             `json:"pageSize"`
	TotalSize     uint32             `json:"totalSize"`
	EntryCount    uint32             `json:"entryCount"`
	Entries       []DTBOEntrySummary `json:"entries"`
	Summary       string             `json:"summary"`
}

const dtboTableMagic uint32 = 0xd7b7ab1e

// InspectDTBO parses an Android dtbo.img header and entry table (strictly read-only) (B5).
func InspectDTBO(imagePath string) (DTBOInspection, error) {
	info, err := os.Stat(imagePath)
	if err != nil {
		return DTBOInspection{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取 DTBO 镜像文件。", imagePath, err)
	}
	f, err := os.Open(imagePath)
	if err != nil {
		return DTBOInspection{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 DTBO 镜像文件。", imagePath, err)
	}
	defer f.Close()

	var hdr [32]byte
	if _, err := f.ReadAt(hdr[:], 0); err != nil {
		return DTBOInspection{}, apperr.Wrap(apperr.CodeCorruptedInput, "DTBO 镜像文件头长度不足。", imagePath, err)
	}
	magic := binary.BigEndian.Uint32(hdr[0:4])
	if magic != dtboTableMagic {
		return DTBOInspection{}, apperr.New(apperr.CodeUnsupportedFormat,
			fmt.Sprintf("文件头魔数 0x%08x 不是标准 Android DTBO（期望 0xd7b7ab1e）。", magic), imagePath)
	}
	totalSize := binary.BigEndian.Uint32(hdr[4:8])
	headerSize := binary.BigEndian.Uint32(hdr[8:12])
	entrySize := binary.BigEndian.Uint32(hdr[12:16])
	entryCount := binary.BigEndian.Uint32(hdr[16:20])
	entriesOffset := binary.BigEndian.Uint32(hdr[20:24])
	pageSize := binary.BigEndian.Uint32(hdr[24:28])
	version := binary.BigEndian.Uint32(hdr[28:32])

	rep := DTBOInspection{
		Path:          imagePath,
		FileBytes:     info.Size(),
		MagicValid:    true,
		HeaderVersion: version,
		PageSize:      pageSize,
		TotalSize:     totalSize,
		EntryCount:    entryCount,
		Entries:       []DTBOEntrySummary{},
	}

	const maxSafeEntrySize = 4096
	const maxReadEntries = 512
	truncated := false
	if entrySize >= 32 && entrySize <= maxSafeEntrySize && entryCount > 0 && entriesOffset >= headerSize {
		limit := entryCount
		if limit > maxReadEntries {
			limit = maxReadEntries
			truncated = true
		}
		ebuf := make([]byte, entrySize)
		for i := uint32(0); i < limit; i++ {
			off := int64(entriesOffset) + int64(i)*int64(entrySize)
			if off < 0 || off+int64(entrySize) > info.Size() {
				truncated = true
				break
			}
			if _, rErr := f.ReadAt(ebuf, off); rErr != nil {
				truncated = true
				break
			}
			rep.Entries = append(rep.Entries, DTBOEntrySummary{
				Index:  int(i),
				Size:   binary.BigEndian.Uint32(ebuf[0:4]),
				Offset: binary.BigEndian.Uint32(ebuf[4:8]),
				ID:     binary.BigEndian.Uint32(ebuf[8:12]),
				Rev:    binary.BigEndian.Uint32(ebuf[12:16]),
			})
		}
	}

	suffix := ""
	if entrySize < 32 || entrySize > maxSafeEntrySize {
		suffix = fmt.Sprintf("（警告：表项长度 %d B 异常，已跳过表项解析）", entrySize)
	} else if truncated {
		suffix = fmt.Sprintf("（仅展示前 %d 项或尾部截断）", len(rep.Entries))
	}
	rep.Summary = fmt.Sprintf("标准 Android DTBO v%d · 共 %d 个设备树覆盖项 · 页大小 %d B · 表总长 %d B%s",
		version, entryCount, pageSize, totalSize, suffix)
	return rep, nil
}
