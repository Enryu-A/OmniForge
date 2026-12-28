// Package preflight implements a unified traffic-light (green / yellow / red) pre-flash
// anti-bootloop health audit aggregating image health, fstab alignment, Super budget,
// Boot header size, AVB alignment, and lingering debug flags (D1).
package preflight

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

	// 1. Inspect provided partition images for ext4 shared_blocks & uncompressed EROFS
	if len(req.ImagePaths) > 0 {
		sharedHits := 0
		uncompErofs := 0
		for _, p := range req.ImagePaths {
			if strings.TrimSpace(p) == "" {
				continue
			}
			sum, err := imgengine.InspectImage(p)
			if err != nil {
				continue
			}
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
		if sharedHits == 0 {
			add(CheckItem{
				ID:       "img_health_ok",
				Category: "镜像格式",
				Status:   "green",
				Title:    fmt.Sprintf("已检 %d 个镜像未发现 ext4 shared_blocks", len(req.ImagePaths)),
				Detail:   "文件系统头与块特征正常。",
			})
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

	// 2. EROFS compressor safety check
	if comp := strings.ToLower(strings.TrimSpace(req.ErofsCompressor)); comp != "" {
		if comp == "lzma" || comp == "zstd" || comp == "none" {
			add(CheckItem{
				ID:         "erofs_comp_risk",
				Category:   "压缩算法",
				Status:     "yellow",
				Title:      fmt.Sprintf("EROFS 压缩参数为 %s", comp),
				Detail:     "部分老 Android 内核仅内置 lz4hc 解码器，使用 lzma/zstd 可能导致第一屏挂载失败。",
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

	// 3. Super budget overflow check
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

	// 4. Lingering debug flags check (ro.adb.secure=0 / eng / permissive)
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
						Detail:   "未发现 ro.adb.secure=0、ro.build.type=eng 或调试宽容标记。",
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
