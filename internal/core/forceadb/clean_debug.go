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
// such as ro.adb.secure=0, ro.debuggable=1, ro.build.type=eng, and omniforge permissive markers (C5).
func ScanOrCleanDebugFlags(workTree string, apply bool) (DebugCleanReport, error) {
	if strings.TrimSpace(workTree) == "" {
		return DebugCleanReport{}, apperr.New(apperr.CodeInvalidPath, "请先选择要扫描或清理的已解包分区目录。", "")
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

	unsafeRules := map[string]struct {
		badVal string
		fixVal string // "" means delete line
		reason string
	}{
		"ro.adb.secure":              {badVal: "0", fixVal: "1", reason: "免授权开放 ADB，公开发布包极度危险"},
		"ro.debuggable":              {badVal: "1", fixVal: "0", reason: "开启全局调试标志，可能导致部分应用安全检测异常"},
		"ro.build.type":              {badVal: "eng", fixVal: "user", reason: "工程构建类型，发布包应为 user"},
		"persist.service.adb.enable": {badVal: "1", fixVal: "", reason: "强开 ADB 残留属性"},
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
			if rule, match := unsafeRules[k]; match && strings.EqualFold(v, rule.badVal) {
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

	// Also check OmniForge SELinux permissive marker file
	permFile := filepath.Join(workTree, "etc", "selinux", "omniforge_selinux_mode.conf")
	if raw, rErr := os.ReadFile(permFile); rErr == nil && strings.Contains(strings.ToLower(string(raw)), "permissive") {
		rep.Findings = append(rep.Findings, DebugFlagFinding{
			FilePath: permFile,
			Key:      "SELINUX",
			Value:    "permissive",
			Action:   "移除调试宽容标记文件",
			Reason:   "发布包建议收紧 SELinux，避免长期处于 Permissive",
		})
		if apply {
			if rmErr := os.Remove(permFile); rmErr == nil {
				rep.ModifiedFiles = append(rep.ModifiedFiles, permFile)
			}
		}
	}

	if len(rep.Findings) == 0 {
		rep.Summary = "未检测到调试残留（ro.adb.secure=0 / eng / permissive），适合公开发布。"
	} else if apply {
		rep.Summary = fmt.Sprintf("已完成发布前安全清理：处理 %d 项调试标志，修改 %d 个文件。", len(rep.Findings), len(rep.ModifiedFiles))
	} else {
		rep.Summary = fmt.Sprintf("发现 %d 项调试包残留标志，建议公开发布前点击「一键安全清理」。", len(rep.Findings))
	}
	return rep, nil
}

func firstOrDelete(v string) string {
	if v == "" {
		return "删除整行"
	}
	return v
}
