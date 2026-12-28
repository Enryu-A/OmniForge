package romdiff

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

// ExportDiffToModuleZIP packages selected changed files (taken from `right`) and changed `.prop` keys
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
	outZip, _, err := sysinfo.ResolveUniqueOutputPath(desiredZip)
	if err != nil {
		return ModuleExportResult{}, err
	}

	f, err := os.OpenFile(outZip, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return ModuleExportResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建模块 ZIP 文件。", outZip, err)
	}
	zw := zip.NewWriter(f)

	propLines := make(map[string]string)
	var skipped []string
	overlayFiles := 0

	for _, rawRel := range selectedPaths {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outZip)
			return ModuleExportResult{}, err
		}
		rel := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(rawRel))), "/")
		if rel == "" || strings.HasPrefix(rel, "..") {
			continue
		}
		cat := ClassifyCategory(rel, nil, nil)
		if cat == "prop" {
			diff, dErr := InspectFileDiff(ctx, mode, left, right, rel)
			if dErr == nil && len(diff.PropChanges) > 0 {
				for _, pc := range diff.PropChanges {
					if pc.Status == "added" || pc.Status == "modified" {
						propLines[pc.Key] = pc.After
					}
				}
				continue
			}
		}
		if cat == "partition" {
			skipped = append(skipped, rel+"（分区镜像不适合放入无损模块）")
			continue
		}

		// Read file payload from right side
		var payload []byte
		var exists bool
		var rErr error
		if mode == "directory" {
			payload, exists, _, _, rErr = readDirTarget(right, rel)
		} else {
			payload, exists, _, rErr = readArchiveTarget(ctx, right, rel)
		}
		if rErr != nil || !exists {
			skipped = append(skipped, rel+"（对照侧不存在或为已删除项）")
			continue
		}
		dest := mapRelPathToModuleDest(rel)
		if dest == "" {
			skipped = append(skipped, rel)
			continue
		}
		w, wErr := zw.Create(dest)
		if wErr != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outZip)
			return ModuleExportResult{}, wErr
		}
		if _, wErr = w.Write(payload); wErr != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outZip)
			return ModuleExportResult{}, wErr
		}
		overlayFiles++
	}

	if overlayFiles == 0 && len(propLines) == 0 {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(outZip)
		return ModuleExportResult{}, apperr.New(apperr.CodeInvalidPath, "所选条目中没有可打包的文件或 Prop 变更（纯删除项或分区镜像已跳过）。", "")
	}

	// Write module.prop
	modProp := fmt.Sprintf("id=%s\nname=%s\nversion=v1.0\nversionCode=1\nauthor=OmniForge\ndescription=Generated from OmniForge Dual-Package Deep Diff (%d files, %d props)\n",
		modID, strings.ReplaceAll(moduleName, "\n", " "), overlayFiles, len(propLines))
	if w, wErr := zw.Create("module.prop"); wErr == nil {
		_, _ = w.Write([]byte(modProp))
	}
	if w, wErr := zw.Create("META-INF/com/google/android/update-binary"); wErr == nil {
		_, _ = w.Write([]byte("#!/sbin/sh\nOUTFD=$2\nZIPFILE=$3\nui_print() { echo \"ui_print $1\" > /proc/self/fd/$OUTFD; echo \"ui_print\" > /proc/self/fd/$OUTFD; }\nui_print \"Installing OmniForge Diff Patch Module...\"\n"))
	}
	if w, wErr := zw.Create("META-INF/com/google/android/updater-script"); wErr == nil {
		_, _ = w.Write([]byte("#MAGISK\n"))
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
		if w, wErr := zw.Create("system.prop"); wErr == nil {
			_, _ = w.Write([]byte(sb.String()))
		}
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outZip)
		return ModuleExportResult{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outZip)
		return ModuleExportResult{}, err
	}

	info, _ := os.Stat(outZip)
	rawZip, _ := os.ReadFile(outZip)
	sum := sha256.Sum256(rawZip)

	return ModuleExportResult{
		ZipPath:      outZip,
		OutputDir:    filepath.Dir(outZip),
		ZipBytes:     info.Size(),
		ZipSHA256:    hex.EncodeToString(sum[:]),
		OverlayFiles: overlayFiles,
		PropCount:    len(propLines),
		SkippedPaths: skipped,
		Summary:      fmt.Sprintf("已从对比差异导出无损模块 ZIP（%d 个文件覆盖，%d 条 system.prop）", overlayFiles, len(propLines)),
	}, nil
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
	for _, rawRel := range selectedPaths {
		if err := ctx.Err(); err != nil {
			return PortingRuleBundle{}, err
		}
		rel := strings.TrimPrefix(path.Clean(filepath.ToSlash(strings.TrimSpace(rawRel))), "/")
		if rel == "" || strings.HasPrefix(rel, "..") {
			continue
		}
		cat := ClassifyCategory(rel, nil, nil)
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
		// Check whether right side has the file or if it was deleted
		var rightExists bool
		if mode == "directory" {
			_, rightExists, _, _, _ = readDirTarget(right, rel)
		} else {
			_, rightExists, _, _ = readArchiveTarget(ctx, right, rel)
		}
		op := "copy_from_donor"
		if !rightExists {
			op = "delete_file"
		}
		bundle.FileRules = append(bundle.FileRules, PortingRuleExportItem{
			Op:        op,
			TargetRel: rel,
		})
	}
	bundle.Summary = fmt.Sprintf("已生成 %d 条文件补丁规则与 %d 条 Prop 变更规则", len(bundle.FileRules), len(bundle.PropRules))
	return bundle, nil
}
