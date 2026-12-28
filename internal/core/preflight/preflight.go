// Package preflight implements a unified traffic-light (green / yellow / red) pre-flash
// anti-bootloop health audit aggregating image health, fstab alignment, Super budget,
// Boot header size, AVB alignment, and lingering debug flags (D1).
package preflight

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/forceadb"
	"omniforge/internal/core/imgengine"
)

// CheckItem represents one traffic-light row in the pre-flash health audit report.
type CheckItem struct {
	ID         string `json:"id"`
	Category   string `json:"category"`
	Status     string `json:"status"` // green | yellow | red
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Suggestion string `json:"suggestion,omitempty"`
}

// AuditRequest configures a pre-flash anti-bootloop check across optional artifacts.
type AuditRequest struct {
	WorkTreeDir      string   `json:"workTreeDir,omitempty"`
	ImagePaths       []string `json:"imagePaths,omitempty"`
	SuperBudgetBytes int64    `json:"superBudgetBytes,omitempty"`
	SuperUsedBytes   int64    `json:"superUsedBytes,omitempty"`
	FstabDir         string   `json:"fstabDir,omitempty"`
	TargetFS         string   `json:"targetFs,omitempty"`
	ErofsCompressor  string   `json:"erofsCompressor,omitempty"`
}

// AuditReport summarizes overall pre-flash safety readiness.
type AuditReport struct {
	OverallStatus string      `json:"overallStatus"` // green | yellow | red
	GreenCount    int         `json:"greenCount"`
	YellowCount   int         `json:"yellowCount"`
	RedCount      int         `json:"redCount"`
	Items         []CheckItem `json:"items"`
	Summary       string      `json:"summary"`
}

// RunAudit executes all applicable anti-bootloop checks and computes traffic-light scores (D1).
func RunAudit(req AuditRequest) AuditReport {
	rep := AuditReport{
		OverallStatus: "green",
		Items:         []CheckItem{},
	}
	add := func(it CheckItem) {
		switch it.Status {
		case "red":
			rep.RedCount++
		case "yellow":
			rep.YellowCount++
		default:
			it.Status = "green"
			rep.GreenCount++
		}
		rep.Items = append(rep.Items, it)
	}

	// 1. Inspect provided partition images for ext4 shared_blocks, unreadable images, & uncompressed EROFS
	if len(req.ImagePaths) > 0 {
		inspectedCount := 0
		failedCount := 0
		sharedHits := 0
		uncompErofs := 0
		for _, p := range req.ImagePaths {
			if strings.TrimSpace(p) == "" {
				continue
			}
			sum, err := imgengine.InspectImage(p)
			if err != nil {
				failedCount++
				add(CheckItem{
					ID:         "img_unreadable_" + filepath.Base(p),
					Category:   "镜像格式",
					Status:     "yellow",
					Title:      fmt.Sprintf("%s 无法识别或已损坏", filepath.Base(p)),
					Detail:     err.Error(),
					Suggestion: "请确认镜像文件存在且为有效的 ext4 / EROFS / Sparse 分区镜像。",
				})
				continue
			}
			inspectedCount++
			if sum.HasSharedBlocks {
				sharedHits++
				add(CheckItem{
					ID:         "img_shared_blocks_" + filepath.Base(p),
					Category:   "镜像格式",
					Status:     "yellow",
					Title:      fmt.Sprintf("%s 含 ext4 shared_blocks 标志", filepath.Base(p)),
					Detail:     "该镜像开启了 ext4 shared_blocks，在设备上无法直接 rw 挂载修改。",
					Suggestion: "通过 OmniForge 解包后重新回打包即可自动消除 shared_blocks。",
				})
			}
			if sum.Filesystem == "erofs" && !sum.IsCompressed {
				uncompErofs++
			}
		}
		if inspectedCount > 0 && sharedHits == 0 {
			add(CheckItem{
				ID:       "img_health_ok",
				Category: "镜像格式",
				Status:   "green",
				Title:    fmt.Sprintf("已检 %d 个镜像未发现 ext4 shared_blocks", inspectedCount),
				Detail:   "文件系统头与块特征正常。",
			})
		} else if inspectedCount == 0 && failedCount > 0 {
			// Already reported individual unreadable warnings above; do not report false-green.
		}
		if uncompErofs > 0 {
			add(CheckItem{
				ID:         "img_erofs_uncomp",
				Category:   "压缩算法",
				Status:     "yellow",
				Title:      fmt.Sprintf("发现 %d 个未压缩 EROFS 镜像", uncompErofs),
				Detail:     "未压缩 EROFS 体积接近原始目录，容易撑爆 super 分区。",
				Suggestion: "回打包建议使用 EROFS lz4hc,4 或 lz4hc,9。",
			})
		}
	}

	// 2. EROFS compressor safety check (handles parameterized lzma,6 / zstd,3 etc.)
	if comp := strings.ToLower(strings.TrimSpace(req.ErofsCompressor)); comp != "" {
		if strings.HasPrefix(comp, "lzma") || strings.HasPrefix(comp, "zstd") || comp == "none" {
			add(CheckItem{
				ID:         "erofs_comp_risk",
				Category:   "压缩算法",
				Status:     "yellow",
				Title:      fmt.Sprintf("EROFS 压缩参数为 %s", comp),
				Detail:     "部分 Android 内核仅默认内置 lz4hc 解码器，使用 lzma/zstd 可能导致第一屏挂载失败；none 容易撑爆 super。",
				Suggestion: "跨机型通用推荐改用 lz4hc,4（高兼容且省空间）。",
			})
		} else {
			add(CheckItem{
				ID:       "erofs_comp_ok",
				Category: "压缩算法",
				Status:   "green",
				Title:    fmt.Sprintf("EROFS 压缩算法 %s 兼容性良好", comp),
				Detail:   "符合 Android 常见内核默认解码支持。",
			})
		}
	}

	// 3. Cross-FS fstab alignment check (D1)
	if fstabDir := strings.TrimSpace(req.FstabDir); fstabDir != "" {
		targetFS := strings.ToLower(strings.TrimSpace(req.TargetFS))
		files, fErr := bootimg.ScanFstabFiles(fstabDir)
		if fErr != nil || len(files) == 0 {
			if targetFS == "ext4" || targetFS == "erofs" {
				add(CheckItem{
					ID:         "fstab_missing_crossfs",
					Category:   "fstab 挂载对齐",
					Status:     "yellow",
					Title:      "已选择跨文件系统转换但未扫描到 fstab 文件",
					Detail:     fmt.Sprintf("目录 %s 中未找到 fstab.*，无法核验是否已改为 %s。", filepath.Base(fstabDir), targetFS),
					Suggestion: "请先解包 vendor_boot 或 vendor，再在「fstab 修补器」中同步挂载文件系统类型。",
				})
			}
		} else {
			otherFS := ""
			if targetFS == "ext4" {
				otherFS = "erofs"
			} else if targetFS == "erofs" {
				otherFS = "ext4"
			}
			mismatchCount := 0
			avbEnabledCount := 0
			for _, ff := range files {
				avbEnabledCount += ff.AVBCount
				if otherFS == "" {
					continue
				}
				// Aggregate by mountpoint and check logical/system partitions (skip physical
				// writable partitions like /mnt/vendor/persist, /vendor/dsp, /mnt/rescue, vm-*).
				hasTarget := make(map[string]bool)
				hasOther := make(map[string]bool)
				for _, e := range ff.Entries {
					mp := strings.ToLower(strings.TrimSpace(e.MountPoint))
					if mp == "" {
						continue
					}
					isLogical := strings.Contains(strings.ToLower(e.FsMgrFlags), "logical")
					isSysMount := mp == "/" || mp == "/system" || mp == "/system_ext" || mp == "/product" ||
						mp == "/vendor" || mp == "/odm" || mp == "/mi_ext" || mp == "/mnt/vendor/mi_ext" ||
						mp == "/vendor_dlkm" || mp == "/system_dlkm" || mp == "/odm_dlkm"
					if !isLogical && !isSysMount {
						continue
					}
					if strings.EqualFold(e.FsType, targetFS) {
						hasTarget[mp] = true
					} else if strings.EqualFold(e.FsType, otherFS) {
						hasOther[mp] = true
					}
				}
				for mp := range hasOther {
					if !hasTarget[mp] {
						mismatchCount++
					}
				}
			}
			if otherFS != "" && mismatchCount > 0 {
				add(CheckItem{
					ID:         "fstab_fs_mismatch",
					Category:   "fstab 挂载对齐",
					Status:     "red",
					Title:      fmt.Sprintf("fstab 中有 %d 个挂载点仅含 %s（缺少 %s 挂载项）！", mismatchCount, otherFS, targetFS),
					Detail:     "跨文件系统回打包后若 fstab 未同步修改，设备将在挂载分区阶段直接卡第一屏。",
					Suggestion: "请点击回打包卡片中的「一键联动修补 fstab」或前往 fstab 修补器同步更新。",
				})
			} else if otherFS != "" {
				add(CheckItem{
					ID:       "fstab_fs_ok",
					Category: "fstab 挂载对齐",
					Status:   "green",
					Title:    fmt.Sprintf("已核验 %d 个 fstab 文件，未发现与目标 %s 冲突的挂载项", len(files), targetFS),
					Detail:   "文件系统挂载声明与目标格式一致。",
				})
			} else if avbEnabledCount > 0 {
				add(CheckItem{
					ID:         "fstab_avb_notice",
					Category:   "fstab 挂载对齐",
					Status:     "yellow",
					Title:      fmt.Sprintf("扫描到 %d 个 fstab 文件（含 %d 条 AVB 校验标志）", len(files), avbEnabledCount),
					Detail:     "修改系统分区后若未配套重签 AVB 或禁用 vbmeta 校验，开机可能被 dm-verity 拦截。",
					Suggestion: "确认已重签 vbmeta（或使用 --flags 3）或在 fstab 中按需处理 avb 标志。",
				})
			} else {
				add(CheckItem{
					ID:       "fstab_scanned_ok",
					Category: "fstab 挂载对齐",
					Status:   "green",
					Title:    fmt.Sprintf("已扫描 %d 个 fstab 文件，未见明显冲突", len(files)),
					Detail:   "fstab 挂载表结构正常。",
				})
			}
		}
	}

	// 4. Super budget overflow check
	if req.SuperBudgetBytes > 0 {
		if req.SuperUsedBytes > req.SuperBudgetBytes {
			overMiB := float64(req.SuperUsedBytes-req.SuperBudgetBytes) / (1024 * 1024)
			add(CheckItem{
				ID:         "super_overflow",
				Category:   "Super 空间",
				Status:     "red",
				Title:      fmt.Sprintf("Super 规划总容量超限 %.1f MiB", overMiB),
				Detail:     "超出目标机型 super 物理分区上限，重组必失败或刷入截断。",
				Suggestion: "优先精简预装 APK、移除非核心 product/my_preload 或将大分区转为 EROFS lz4hc,4。",
			})
		} else {
			freeMiB := float64(req.SuperBudgetBytes-req.SuperUsedBytes) / (1024 * 1024)
			status := "green"
			if freeMiB < 64 {
				status = "yellow"
			}
			add(CheckItem{
				ID:       "super_budget_ok",
				Category: "Super 空间",
				Status:   status,
				Title:    fmt.Sprintf("Super 空间在安全范围内（剩余 %.1f MiB）", freeMiB),
				Detail:   "逻辑分区总大小未超出物理设备容量上限。",
			})
		}
	}

	// 5. Lingering debug flags check (ro.adb.secure=0 / eng / userdebug / permissive)
	if wt := strings.TrimSpace(req.WorkTreeDir); wt != "" {
		if st, err := os.Stat(wt); err == nil && st.IsDir() {
			cleanRep, cErr := forceadb.ScanOrCleanDebugFlags(wt, false)
			if cErr == nil {
				if len(cleanRep.Findings) > 0 {
					add(CheckItem{
						ID:         "debug_flags_found",
						Category:   "安全与调试残留",
						Status:     "yellow",
						Title:      fmt.Sprintf("检测到 %d 项调试包残留标志", len(cleanRep.Findings)),
						Detail:     cleanRep.Summary,
						Suggestion: "如为公开发布包，请点击「改包与注入 → 强开 ADB → 发布前一键安全清理」。",
					})
				} else {
					add(CheckItem{
						ID:       "debug_flags_clean",
						Category: "安全与调试残留",
						Status:   "green",
						Title:    "工作树无调试标志残留",
						Detail:   "未发现 ro.adb.secure=0、ro.build.type=eng/userdebug 或调试宽容标记。",
					})
				}
			}
		}
	}

	if len(rep.Items) == 0 {
		add(CheckItem{
			ID:       "preflight_empty",
			Category: "体检范围",
			Status:   "yellow",
			Title:    "尚未选中工作树、镜像或 Super 数据",
			Detail:   "请先选择已解包分区、成品镜像或在移植看板完成分区扫描后再运行刷前体检。",
		})
	}

	if rep.RedCount > 0 {
		rep.OverallStatus = "red"
		rep.Summary = fmt.Sprintf("红灯拦截：%d 项严重风险 · %d 项警告 · %d 项通过", rep.RedCount, rep.YellowCount, rep.GreenCount)
	} else if rep.YellowCount > 0 {
		rep.OverallStatus = "yellow"
		rep.Summary = fmt.Sprintf("黄灯提示：%d 项需确认 · %d 项通过（无阻断项）", rep.YellowCount, rep.GreenCount)
	} else {
		rep.OverallStatus = "green"
		rep.Summary = fmt.Sprintf("绿灯通过：全部 %d 项防卡米体检正常", rep.GreenCount)
	}
	return rep
}
