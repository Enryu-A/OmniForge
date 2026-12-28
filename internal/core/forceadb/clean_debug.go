package forceadb

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

// DebugFlagFinding describes one lingering debug / insecure flag found in a worktree (C5).
type DebugFlagFinding struct {
	FilePath string `json:"filePath"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	Action   string `json:"action"` // reset_or_remove
	Reason   string `json:"reason"`
}

// DebugCleanReport summarizes scanning or cleaning debug flags prior to public ROM release (C5).
type DebugCleanReport struct {
	WorkTree      string             `json:"workTree"`
	Applied       bool               `json:"applied"`
	Findings      []DebugFlagFinding `json:"findings"`
	ModifiedFiles []string           `json:"modifiedFiles,omitempty"`
	Summary       string             `json:"summary"`
}

// ScanOrCleanDebugFlags inspects (apply=false) or cleans (apply=true) lingering debug-only flags
// such as ro.adb.secure=0, ro.debuggable=1, ro.build.type=eng/userdebug, persist.sys.usb.config=*adb*,
// OmniForge init.rc triggers, and SELinux permissive markers (C5).
func ScanOrCleanDebugFlags(workTree string, apply bool) (DebugCleanReport, error) {
	if strings.TrimSpace(workTree) == "" {
		return DebugCleanReport{}, apperr.New(apperr.CodeInvalidPath, "请先选择要扫描或清理的已解包分区目录。", "")
	}
	if st, err := os.Stat(workTree); err != nil || !st.IsDir() {
		return DebugCleanReport{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的已解包分区或 Ramdisk 目录。", workTree, err)
	}
	rep := DebugCleanReport{
		WorkTree: workTree,
		Applied:  apply,
		Findings: []DebugFlagFinding{},
	}

	propFiles, err := discoverPropFiles(workTree)
	if err != nil {
		return DebugCleanReport{}, err
	}

	type unsafeRule struct {
		badVals []string
		fixVal  string // "" means delete line
		reason  string
	}
	unsafeRules := map[string]unsafeRule{
		"ro.adb.secure":              {badVals: []string{"0"}, fixVal: "1", reason: "免授权开放 ADB，公开发布包极度危险"},
		"ro.debuggable":              {badVals: []string{"1"}, fixVal: "0", reason: "开启全局调试标志，可能导致部分应用安全检测异常"},
		"ro.build.type":              {badVals: []string{"eng", "userdebug"}, fixVal: "user", reason: "调试构建类型，公开发布包应为 user"},
		"persist.service.adb.enable": {badVals: []string{"1"}, fixVal: "", reason: "强开 ADB 残留属性"},
	}

	for _, pf := range propFiles {
		raw, rErr := os.ReadFile(pf)
		if rErr != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		changed := false
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "#") {
				out = append(out, line)
				continue
			}
			k, v, ok := strings.Cut(trim, "=")
			if !ok {
				out = append(out, line)
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)

			// Special handling for persist.sys.usb.config containing adb (e.g. mtp,adb)
			if k == "persist.sys.usb.config" && usbConfigHasADB(v) {
				cleanedUSB := stripADBFromUSBConfig(v)
				rep.Findings = append(rep.Findings, DebugFlagFinding{
					FilePath: pf,
					Key:      k,
					Value:    v,
					Action:   fmt.Sprintf("设为 %s", firstOrDelete(cleanedUSB)),
					Reason:   "默认 USB 模式包含 adb，公开发布包建议去除",
				})
				if apply {
					changed = true
					if cleanedUSB != "" {
						out = append(out, k+"="+cleanedUSB)
					}
					continue
				}
			} else if rule, match := unsafeRules[k]; match && matchesAnyFold(v, rule.badVals) {
				rep.Findings = append(rep.Findings, DebugFlagFinding{
					FilePath: pf,
					Key:      k,
					Value:    v,
					Action:   fmt.Sprintf("设为 %s", firstOrDelete(rule.fixVal)),
					Reason:   rule.reason,
				})
				if apply {
					changed = true
					if rule.fixVal != "" {
						out = append(out, k+"="+rule.fixVal)
					}
					continue
				}
			}
			out = append(out, line)
		}
		if apply && changed {
			if wErr := os.WriteFile(pf, []byte(strings.Join(out, "\n")), 0o644); wErr != nil {
				return DebugCleanReport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写回清理后的 Prop 文件失败。", pf, wErr)
			}
			rep.ModifiedFiles = append(rep.ModifiedFiles, pf)
		}
	}

	// Check OmniForge SELinux permissive marker files (both standard & SAR system/ layout)
	permCandidates := []string{
		filepath.Join(workTree, "etc", "selinux", "omniforge_selinux_mode.conf"),
		filepath.Join(workTree, "system", "etc", "selinux", "omniforge_selinux_mode.conf"),
	}
	for _, permFile := range permCandidates {
		if raw, rErr := os.ReadFile(permFile); rErr == nil && strings.Contains(strings.ToLower(string(raw)), "permissive") {
			rep.Findings = append(rep.Findings, DebugFlagFinding{
				FilePath: permFile,
				Key:      "SELINUX",
				Value:    "permissive",
				Action:   "移除调试宽容标记文件",
				Reason:   "发布包建议收紧 SELinux，避免长期处于 Permissive",
			})
			if apply {
				if rmErr := os.Remove(permFile); rmErr != nil {
					return DebugCleanReport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法移除 SELinux 调试宽容标记文件。", permFile, rmErr)
				}
				rep.ModifiedFiles = append(rep.ModifiedFiles, permFile)
			}
		}
	}

	// Check OmniForge Force-ADB init.rc trigger snippet
	initRC := filepath.Join(workTree, "init.rc")
	if raw, rErr := os.ReadFile(initRC); rErr == nil && strings.Contains(string(raw), "# OmniForge Force-ADB") {
		rep.Findings = append(rep.Findings, DebugFlagFinding{
			FilePath: initRC,
			Key:      "init.rc",
			Value:    "OmniForge Force-ADB trigger",
			Action:   "移除 init.rc 强开 ADB 触发段",
			Reason:   "Ramdisk 强开 ADB 调试注入段，公开发布包应清理",
		})
		if apply {
			cleaned := stripInitRCForceADB(string(raw))
			if wErr := os.WriteFile(initRC, []byte(cleaned), 0o644); wErr != nil {
				return DebugCleanReport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写回清理后的 init.rc 失败。", initRC, wErr)
			}
			rep.ModifiedFiles = append(rep.ModifiedFiles, initRC)
		}
	}

	if len(rep.Findings) == 0 {
		rep.Summary = "未检测到调试残留（ro.adb.secure=0 / userdebug / eng / permissive），适合公开发布。"
	} else if apply {
		rep.Summary = fmt.Sprintf("已清理 %d 项调试安全残留（更新 %d 个文件），请重新回打包。", len(rep.Findings), len(rep.ModifiedFiles))
	} else {
		rep.Summary = fmt.Sprintf("扫描到 %d 项发布前安全风险（含调试标志），建议一键清理后再公开发布。", len(rep.Findings))
	}
	return rep, nil
}

func matchesAnyFold(v string, targets []string) bool {
	for _, t := range targets {
		if strings.EqualFold(v, t) {
			return true
		}
	}
	return false
}

func usbConfigHasADB(val string) bool {
	for _, tok := range strings.Split(strings.ToLower(val), ",") {
		if strings.TrimSpace(tok) == "adb" {
			return true
		}
	}
	return false
}

func stripADBFromUSBConfig(val string) string {
	var keep []string
	for _, tok := range strings.Split(val, ",") {
		t := strings.TrimSpace(tok)
		if t != "" && !strings.EqualFold(t, "adb") {
			keep = append(keep, t)
		}
	}
	return strings.Join(keep, ",")
}

func stripInitRCForceADB(content string) string {
	idx := strings.Index(content, "# OmniForge Force-ADB")
	if idx < 0 {
		return content
	}
	return strings.TrimRight(content[:idx], "\r\n") + "\n"
}

func firstOrDelete(v string) string {
	if v == "" {
		return "删除该行"
	}
	return v
}
