package porting

import (
	"debug/elf"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
)

// ELFDependencyEntry describes one checked ELF binary/.so and any missing DT_NEEDED libraries (F2).
type ELFDependencyEntry struct {
	BinaryRelPath string   `json:"binaryRelPath"`
	Arch          string   `json:"arch"` // arm64 | arm | x86_64 | other
	NeededCount   int      `json:"neededCount"`
	MissingLibs   []string `json:"missingLibs"`
	DonorFound    []string `json:"donorFound,omitempty"`
}

// ELFDependencyReport summarizes missing .so dynamic library dependencies across targetRoot (F2).
type ELFDependencyReport struct {
	TargetRoot      string               `json:"targetRoot"`
	DonorRoot       string               `json:"donorRoot,omitempty"`
	ScannedBinaries int                  `json:"scannedBinaries"`
	TotalFound      int                  `json:"totalFound,omitempty"`
	Truncated       bool                 `json:"truncated,omitempty"`
	MissingTotal    int                  `json:"missingTotal"`
	UniqueMissing   []string             `json:"uniqueMissing"`
	Entries         []ELFDependencyEntry `json:"entries"`
	Summary         string               `json:"summary"`
}

// Standard Android NDK / Bionic / system baseline libraries always present in /system/lib64 on devices
// even when inspecting a single vendor/odm/product partition worktree.
var androidSystemBaselineLibs = map[string]bool{
	"libc.so": true, "libm.so": true, "libdl.so": true, "liblog.so": true,
	"libz.so": true, "libstdc++.so": true, "libc++.so": true, "libandroid.so": true,
	"libbinder.so": true, "libbinder_ndk.so": true, "libutils.so": true, "libcutils.so": true,
	"libbase.so": true, "libhidlbase.so": true, "libhardware.so": true, "libnativewindow.so": true,
	"libEGL.so": true, "libGLESv2.so": true, "libGLESv3.so": true, "libvulkan.so": true,
}

type archLibKey struct {
	arch string
	name string
}

// CheckELFDependencies parses ELF DT_NEEDED entries for specified paths (or all .so/bin under targetRoot)
// with architecture-aware matching (arm64 vs arm) and reports libraries missing from targetRoot (F2).
func CheckELFDependencies(targetRoot, donorRoot string, specificRelPaths []string) (ELFDependencyReport, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return ELFDependencyReport{}, apperr.New(apperr.CodeInvalidPath, "依赖体检需要指定目标已解包工作树目录。", "")
	}
	if st, err := os.Stat(targetRoot); err != nil || !st.IsDir() {
		return ELFDependencyReport{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的目标已解包工作树目录。", targetRoot, err)
	}

	targetLibs := indexSharedLibsByArch(targetRoot)
	donorLibs := map[archLibKey]string{}
	if strings.TrimSpace(donorRoot) != "" {
		if st, err := os.Stat(donorRoot); err == nil && st.IsDir() {
			donorLibs = indexSharedLibsByArch(donorRoot)
		}
	}

	const maxScanCandidates = 4000
	var candidates []string
	totalFound := 0
	truncated := false

	if len(specificRelPaths) > 0 {
		for _, rawRel := range specificRelPaths {
			clean := filepath.Clean(filepath.FromSlash(strings.TrimLeft(strings.TrimSpace(rawRel), "/\\")))
			if clean == "" || !filepath.IsLocal(clean) {
				continue
			}
			full := filepath.Join(targetRoot, clean)
			if st, err := os.Stat(full); err == nil && !st.IsDir() {
				candidates = append(candidates, full)
				totalFound++
			}
		}
	} else {
		_ = filepath.WalkDir(targetRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			low := strings.ToLower(d.Name())
			slash := strings.ToLower(filepath.ToSlash(p))
			if strings.HasSuffix(low, ".so") || strings.Contains(slash, "/bin/") {
				totalFound++
				if len(candidates) < maxScanCandidates {
					candidates = append(candidates, p)
				} else {
					truncated = true
				}
			}
			return nil
		})
	}

	rep := ELFDependencyReport{
		TargetRoot:    targetRoot,
		DonorRoot:     donorRoot,
		TotalFound:    totalFound,
		Truncated:     truncated,
		UniqueMissing: []string{},
		Entries:       []ELFDependencyEntry{},
	}
	uniqueMissing := make(map[string]bool)

	for _, full := range candidates {
		ef, err := elf.Open(full)
		if err != nil {
			continue
		}
		needed, _ := ef.ImportedLibraries()
		arch := elfMachineToArch(ef.Machine)
		_ = ef.Close()
		rep.ScannedBinaries++

		var missing, donorHas []string
		for _, lib := range needed {
			if androidSystemBaselineLibs[lib] {
				continue
			}
			if hasLibForArch(targetLibs, arch, lib) {
				continue
			}
			missing = append(missing, lib)
			uniqueMissing[fmt.Sprintf("%s (%s)", lib, arch)] = true
			if dp, ok := lookupLibForArch(donorLibs, arch, lib); ok {
				donorHas = append(donorHas, fmt.Sprintf("%s (%s)", lib, dp))
			}
		}
		if len(missing) > 0 {
			rel, _ := filepath.Rel(targetRoot, full)
			rep.Entries = append(rep.Entries, ELFDependencyEntry{
				BinaryRelPath: filepath.ToSlash(rel),
				Arch:          arch,
				NeededCount:   len(needed),
				MissingLibs:   missing,
				DonorFound:    donorHas,
			})
		}
	}

	for k := range uniqueMissing {
		rep.UniqueMissing = append(rep.UniqueMissing, k)
	}
	slices.Sort(rep.UniqueMissing)
	rep.MissingTotal = len(rep.UniqueMissing)
	if len(rep.Entries) > 300 {
		rep.Entries = rep.Entries[:300]
	}

	truncSuffix := ""
	if truncated {
		truncSuffix = fmt.Sprintf("（目录共 %d 个候选文件，已扫描前 %d 个）", totalFound, maxScanCandidates)
	}
	if rep.MissingTotal == 0 {
		rep.Summary = fmt.Sprintf("已扫描 %d 个 ELF 二进制/库，未发现缺失动态库依赖%s。", rep.ScannedBinaries, truncSuffix)
	} else {
		rep.Summary = fmt.Sprintf("扫描 %d 个 ELF：发现 %d 个文件共缺 %d 项同架构动态库依赖%s！",
			rep.ScannedBinaries, len(rep.Entries), rep.MissingTotal, truncSuffix)
	}
	return rep, nil
}

func elfMachineToArch(m elf.Machine) string {
	switch m {
	case elf.EM_AARCH64:
		return "arm64"
	case elf.EM_ARM:
		return "arm"
	case elf.EM_X86_64:
		return "x86_64"
	default:
		return "other"
	}
}

func inferArchFromLibPath(slashPath string) string {
	low := strings.ToLower(slashPath)
	if strings.Contains(low, "/lib64/") || strings.HasPrefix(low, "lib64/") {
		return "arm64"
	}
	if strings.Contains(low, "/lib/") || strings.HasPrefix(low, "lib/") {
		return "arm"
	}
	return "any"
}

func hasLibForArch(idx map[archLibKey]string, arch, lib string) bool {
	_, ok := lookupLibForArch(idx, arch, lib)
	return ok
}

func lookupLibForArch(idx map[archLibKey]string, arch, lib string) (string, bool) {
	if p, ok := idx[archLibKey{arch: arch, name: lib}]; ok {
		return p, true
	}
	if p, ok := idx[archLibKey{arch: "any", name: lib}]; ok {
		return p, true
	}
	return "", false
}

func indexSharedLibsByArch(root string) map[archLibKey]string {
	idx := make(map[archLibKey]string)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".so") {
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return nil
		}
		relPosix := filepath.ToSlash(rel)
		arch := "any"
		if ef, eErr := elf.Open(p); eErr == nil {
			arch = elfMachineToArch(ef.Machine)
			_ = ef.Close()
		} else {
			arch = inferArchFromLibPath(relPosix)
		}
		key := archLibKey{arch: arch, name: d.Name()}
		if _, exists := idx[key]; !exists {
			idx[key] = relPosix
		}
		return nil
	})
	return idx
}
