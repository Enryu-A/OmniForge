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

// CheckELFDependencies parses ELF DT_NEEDED entries for specified paths (or all .so/bin under targetRoot)
// and reports libraries missing from targetRoot (and whether donorRoot contains them) (F2).
func CheckELFDependencies(targetRoot, donorRoot string, specificRelPaths []string) (ELFDependencyReport, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return ELFDependencyReport{}, apperr.New(apperr.CodeInvalidPath, "依赖体检需要指定目标已解包工作树目录。", "")
	}
	targetLibs := indexSharedLibs(targetRoot)
	donorLibs := map[string]string{}
	if strings.TrimSpace(donorRoot) != "" {
		donorLibs = indexSharedLibs(donorRoot)
	}

	var candidates []string
	if len(specificRelPaths) > 0 {
		for _, rel := range specificRelPaths {
			full := filepath.Join(targetRoot, filepath.FromSlash(strings.TrimLeft(rel, "/\\")))
			if st, err := os.Stat(full); err == nil && !st.IsDir() {
				candidates = append(candidates, full)
			}
		}
	} else {
		_ = filepath.WalkDir(targetRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			low := strings.ToLower(d.Name())
			slash := strings.ToLower(filepath.ToSlash(p))
			if strings.HasSuffix(low, ".so") || strings.Contains(slash, "/bin/") {
				candidates = append(candidates, p)
				if len(candidates) >= 600 {
					return fs.SkipAll
				}
			}
			return nil
		})
	}

	rep := ELFDependencyReport{
		TargetRoot:    targetRoot,
		DonorRoot:     donorRoot,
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
		arch := "other"
		switch ef.Machine {
		case elf.EM_AARCH64:
			arch = "arm64"
		case elf.EM_ARM:
			arch = "arm"
		case elf.EM_X86_64:
			arch = "x86_64"
		}
		_ = ef.Close()
		rep.ScannedBinaries++

		var missing, donorHas []string
		for _, lib := range needed {
			if androidSystemBaselineLibs[lib] {
				continue
			}
			if _, ok := targetLibs[lib]; ok {
				continue
			}
			missing = append(missing, lib)
			uniqueMissing[lib] = true
			if dp, ok := donorLibs[lib]; ok {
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
			rep.MissingTotal += len(missing)
		}
	}

	for lib := range uniqueMissing {
		rep.UniqueMissing = append(rep.UniqueMissing, lib)
	}
	slices.Sort(rep.UniqueMissing)

	if len(rep.UniqueMissing) == 0 {
		rep.Summary = fmt.Sprintf("已扫描 %d 个 ELF 二进制 / .so，未发现缺失动态库依赖。", rep.ScannedBinaries)
	} else {
		rep.Summary = fmt.Sprintf("已扫描 %d 个 ELF，检出 %d 个文件共缺 %d 种 .so 动态库。",
			rep.ScannedBinaries, len(rep.Entries), len(rep.UniqueMissing))
	}
	return rep, nil
}

func indexSharedLibs(root string) map[string]string {
	out := make(map[string]string)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".so") {
			if _, exists := out[d.Name()]; !exists {
				if rel, rErr := filepath.Rel(root, p); rErr == nil {
					out[d.Name()] = filepath.ToSlash(rel)
				}
			}
		}
		return nil
	})
	return out
}
