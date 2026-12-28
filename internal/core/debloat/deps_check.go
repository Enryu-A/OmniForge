package debloat

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DependencyConflict describes a reverse dependency warning when removing a preinstalled app (C1).
type DependencyConflict struct {
	TargetRelPath string   `json:"targetRelPath"`
	TargetPackage string   `json:"targetPackage"`
	Severity      string   `json:"severity"` // high | warn
	ReferencedBy  []string `json:"referencedBy"`
	Reason        string   `json:"reason"`
}

// DependencyCheckReport aggregates all reverse-dependency warnings for selected removals (C1).
type DependencyCheckReport struct {
	CheckedCount  int                  `json:"checkedCount"`
	ConflictCount int                  `json:"conflictCount"`
	Conflicts     []DependencyConflict `json:"conflicts"`
	Summary       string               `json:"summary"`
}

// CheckRemovalDependencies cross-checks selected app removals against remaining apps' UAD-ng
// dependency metadata and XML / init.rc / permissions references inside workTree (C1).
func CheckRemovalDependencies(workTree string, selectedRelPaths []string, allApps []AppItem) DependencyCheckReport {
	rep := DependencyCheckReport{
		CheckedCount: len(selectedRelPaths),
		Conflicts:    []DependencyConflict{},
	}
	if len(selectedRelPaths) == 0 {
		rep.Summary = "未勾选任何待精简应用。"
		return rep
	}

	selSet := make(map[string]bool, len(selectedRelPaths))
	for _, p := range selectedRelPaths {
		selSet[filepath.ToSlash(strings.TrimSpace(p))] = true
	}

	byRel := make(map[string]AppItem, len(allApps))
	for _, a := range allApps {
		byRel[filepath.ToSlash(a.RelPath)] = a
	}

	// Build reverse map: dependency pkg -> remaining (unselected) apps that declare it
	depToDependents := make(map[string][]string)
	for _, a := range allApps {
		rel := filepath.ToSlash(a.RelPath)
		if selSet[rel] {
			continue
		}
		label := a.DisplayName
		if label == "" {
			label = a.PackageName
		}
		if label == "" {
			label = a.DirName
		}
		for _, dep := range a.Dependencies {
			d := strings.ToLower(strings.TrimSpace(dep))
			if d != "" {
				depToDependents[d] = append(depToDependents[d], label)
			}
		}
	}

	// Scan small etc/permissions + etc/sysconfig + etc/init XML/RC files in workTree for package references
	etcRefs := make(map[string][]string)
	targetPkgs := make([]string, 0, len(selectedRelPaths))
	for _, rel := range selectedRelPaths {
		if a, ok := byRel[filepath.ToSlash(rel)]; ok && a.PackageName != "" {
			targetPkgs = append(targetPkgs, a.PackageName)
		}
	}
	if strings.TrimSpace(workTree) != "" && len(targetPkgs) > 0 {
		_ = filepath.WalkDir(workTree, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			low := strings.ToLower(filepath.ToSlash(p))
			if !strings.Contains(low, "/etc/") || (!strings.HasSuffix(low, ".xml") && !strings.HasSuffix(low, ".rc")) {
				return nil
			}
			info, iErr := d.Info()
			if iErr != nil || info.Size() > 512<<10 {
				return nil
			}
			raw, rErr := os.ReadFile(p)
			if rErr != nil {
				return nil
			}
			text := string(raw)
			relFile, _ := filepath.Rel(workTree, p)
			for _, pkg := range targetPkgs {
				if containsPackageToken(text, pkg) {
					etcRefs[strings.ToLower(pkg)] = append(etcRefs[strings.ToLower(pkg)], filepath.ToSlash(relFile))
				}
			}
			return nil
		})
	}

	for _, rawRel := range selectedRelPaths {
		rel := filepath.ToSlash(strings.TrimSpace(rawRel))
		a, ok := byRel[rel]
		if !ok {
			continue
		}
		pkgLow := strings.ToLower(strings.TrimSpace(a.PackageName))
		var refs []string
		if pkgLow != "" {
			refs = append(refs, depToDependents[pkgLow]...)
			for _, xf := range etcRefs[pkgLow] {
				refs = append(refs, "配置引用:"+xf)
			}
		}
		slices.Sort(refs)
		refs = slices.Compact(refs)

		if len(refs) > 0 || a.RiskLevel == "high" || a.RemovalSafety == "unsafe" {
			sev := "warn"
			reason := fmt.Sprintf("被 %d 处其他应用或系统配置引用，删除可能导致关联功能异常", len(refs))
			if a.RiskLevel == "high" || a.RemovalSafety == "unsafe" {
				sev = "high"
				if a.ImpactWarningZh != "" {
					reason = a.ImpactWarningZh
				} else {
					reason = "高危核心系统组件，删除可能导致开机卡米或系统崩溃"
				}
			}
			rep.Conflicts = append(rep.Conflicts, DependencyConflict{
				TargetRelPath: rel,
				TargetPackage: a.PackageName,
				Severity:      sev,
				ReferencedBy:  refs,
				Reason:        reason,
			})
		}
	}

	rep.ConflictCount = len(rep.Conflicts)
	if rep.ConflictCount == 0 {
		rep.Summary = fmt.Sprintf("已核查 %d 项待精简应用，未发现高危核心组件或显式反向依赖冲突。", rep.CheckedCount)
	} else {
		rep.Summary = fmt.Sprintf("依赖反查发现 %d 项潜在风险（含高危组件或系统配置引用），请先逐条核对。", rep.ConflictCount)
	}
	return rep
}

func isPkgChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-'
}

// containsPackageToken checks for whole-token occurrences of pkg so "com.android.chrome"
// does not falsely match "com.android.chromecast".
func containsPackageToken(text, pkg string) bool {
	if pkg == "" || len(text) < len(pkg) {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(text[offset:], pkg)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(pkg)
		leftOK := start == 0 || !isPkgChar(text[start-1])
		rightOK := end == len(text) || !isPkgChar(text[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
		if offset >= len(text) {
			return false
		}
	}
}
