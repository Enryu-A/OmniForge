package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/forceadb"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/preflight"
	"omniforge/internal/core/romdiff"
	"omniforge/internal/core/semantic"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/sysmodule"
	"omniforge/internal/core/taskqueue"
)

// ===== A1: Deep Compare -> Export Module / Porting Rules =====

func (s *Service) ExportCompareDiffToModule(
	mode, left, right string,
	selectedPaths []string,
	outputDir, moduleName string,
) Response[romdiff.ModuleExportResult] {
	if strings.TrimSpace(outputDir) == "" {
		outputDir = s.settingsMgr.Get().Paths.ProjectsDir
	}
	res, err := romdiff.ExportDiffToModuleZIP(context.Background(), mode, left, right, selectedPaths, outputDir, moduleName)
	if err != nil {
		return errResp[romdiff.ModuleExportResult](s.logger, "compare", err)
	}
	s.logger.Info("compare", res.Summary, "zip="+res.ZipPath)
	return okResp(res)
}

func (s *Service) BuildComparePortingRules(
	mode, left, right string,
	selectedPaths []string,
) Response[romdiff.PortingRuleBundle] {
	res, err := romdiff.BuildPortingRulesFromDiff(context.Background(), mode, left, right, selectedPaths)
	if err != nil {
		return errResp[romdiff.PortingRuleBundle](s.logger, "compare", err)
	}
	return okResp(res)
}

// ===== A3: One-Click Slim & Repack =====

func (s *Service) RunWorkTreeSlimAndRepack(workTree string, relPaths []string) Response[string] {
	if strings.TrimSpace(workTree) == "" {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请先选择已解包分区目录。", ""))
	}
	if len(relPaths) == 0 {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请至少勾选一项预装应用再执行纯瘦身重打。", ""))
	}
	proj, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	bundle, bErr := fsctx.Load(proj.ContextDir)
	if bErr != nil {
		return errResp[string](s.logger, "debloat", bErr)
	}
	partName := bundle.Meta.PartitionName
	fsType := bundle.Meta.FilesystemType
	id, err := s.queue.Submit("slim_repack", "纯瘦身重打 · "+partName, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(15, fmt.Sprintf("正在按清单精简 %d 项预装应用…", len(relPaths)))
		rmRes, rErr := debloat.RemoveFromWorkTree(ctx, proj.WorkTree, partName, relPaths)
		if rErr != nil {
			return nil, rErr
		}
		rep.Report(50, fmt.Sprintf("精简完成（已释放 %s），正在原格式回打包 %s…", sysinfo.FormatBytesHuman(uint64(max(int64(0), rmRes.FreedBytes))), fsType))
		if strings.EqualFold(fsType, "erofs") {
			r := s.RepackErofs(proj.WorkTree)
			if !r.OK {
				return nil, apperr.New(apperr.CodeInternalError, r.Error.UserMessage, "")
			}
			return map[string]any{
				"removedCount": rmRes.RemovedCount,
				"freedBytes":   rmRes.FreedBytes,
				"repackTaskId": r.Data,
				"summary":      fmt.Sprintf("已精简 %d 项（释放 %s）并提交 EROFS 回打包任务", rmRes.RemovedCount, sysinfo.FormatBytesHuman(uint64(max(int64(0), rmRes.FreedBytes)))),
			}, nil
		}
		r := s.RepackExt4(proj.WorkTree)
		if !r.OK {
			return nil, apperr.New(apperr.CodeInternalError, r.Error.UserMessage, "")
		}
		return map[string]any{
			"removedCount": rmRes.RemovedCount,
			"freedBytes":   rmRes.FreedBytes,
			"repackTaskId": r.Data,
			"summary":      fmt.Sprintf("已精简 %d 项（释放 %s）并提交 ext4 回打包任务", rmRes.RemovedCount, sysinfo.FormatBytesHuman(uint64(max(int64(0), rmRes.FreedBytes)))),
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	return okResp(id)
}

// ===== A4: Payload SHA-256 & Incremental Dependency Manifest Export =====

func (s *Service) ExportPayloadManifestDialog(inputPath string) Response[string] {
	if strings.TrimSpace(inputPath) == "" {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInvalidPath, "请先选择并体检 payload.bin 或 OTA ZIP。", ""))
	}
	insp, err := payload.Inspect(context.Background(), inputPath)
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出 Payload 分区 SHA-256 与增量预检清单",
		DefaultFilename: fmt.Sprintf("payload-manifest-%s.md", time.Now().Format("20060102-150405")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "Markdown (*.md)", Pattern: "*.md"}},
	})
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	var sb strings.Builder
	sb.WriteString("# OmniForge Payload 分区校验与增量预检清单\n\n")
	fmt.Fprintf(&sb, "- 源文件：`%s`\n", insp.InputPath)
	fmt.Fprintf(&sb, "- 格式版本：v%d（minor=%d · 块大小 %d B）\n", insp.FormatVersion, insp.MinorVersion, insp.BlockSize)
	fmt.Fprintf(&sb, "- 安全补丁：`%s`\n", insp.SecurityPatchLevel)
	if insp.IsIncremental {
		sb.WriteString("- **⚠️ 增量 OTA 包提示**：该包包含差分操作（SOURCE_COPY / BSDIFF / PUFFDIFF），不能直接从零提取完整镜像，必须先提供对应基线版本的源分区镜像。\n")
	} else {
		sb.WriteString("- **全量 OTA 包**：可直接离线提取全部独立分区镜像。\n")
	}
	sb.WriteString("\n| 分区名 | 大小 | 操作数 | 编码 | 声明 SHA-256 |\n| --- | --- | --- | --- | --- |\n")
	for _, p := range insp.Partitions {
		fmt.Fprintf(&sb, "| %s | %s | %d | %s | `%s` |\n",
			p.Name, sysinfo.FormatBytesHuman(p.SizeBytes), p.OpCount, strings.Join(p.Codecs, ","), p.DeclaredSHA256)
	}
	if err := os.WriteFile(dst, []byte(sb.String()), 0o644); err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	return okResp(dst)
}

// ===== B1: Repack Size Delta + Super Space Simulation =====

type SuperFitSimulation struct {
	PartitionName    string `json:"partitionName"`
	OriginalBytes    int64  `json:"originalBytes"`
	RepackedBytes    int64  `json:"repackedBytes"`
	DeltaBytes       int64  `json:"deltaBytes"`
	SuperTotalBytes  int64  `json:"superTotalBytes"`
	SuperUsedAfter   int64  `json:"superUsedAfter"`
	SuperFreeAfter   int64  `json:"superFreeAfter"`
	WillOverflow     bool   `json:"willOverflow"`
	RecommendErofs   bool   `json:"recommendErofs"`
	Summary          string `json:"summary"`
}

func (s *Service) SimulateSuperFit(repackedImgPath, partitionName, superPath string) Response[SuperFitSimulation] {
	st, err := os.Stat(repackedImgPath)
	if err != nil {
		return errResp[SuperFitSimulation](s.logger, "super", apperr.Wrap(apperr.CodeFileNotFound, "找不到回打包产物镜像。", repackedImgPath, err))
	}
	repackedSz := st.Size()
	if sum, iErr := imgengine.InspectImage(repackedImgPath); iErr == nil && sum.LogicalBytes > 0 {
		repackedSz = sum.LogicalBytes
	}
	sim := SuperFitSimulation{
		PartitionName: partitionName,
		RepackedBytes: repackedSz,
	}
	if strings.TrimSpace(superPath) != "" {
		if img, lErr := superimage.Open(context.Background(), superPath, 0); lErr == nil {
			layout := img.Layout
			_ = img.Close()
			var totalCap, used int64
			for _, dev := range layout.Devices {
				totalCap += int64(dev.SizeBytes)
			}
			if totalCap == 0 {
				totalCap = layout.LogicalBytes
			}
			targetNorm := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(partitionName)), "_a"), "_b")
			for _, p := range layout.Partitions {
				pNorm := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(p.Name), "_a"), "_b")
				if pNorm == targetNorm && sim.OriginalBytes == 0 {
					sim.OriginalBytes = p.SizeBytes
					used += repackedSz
				} else {
					used += p.SizeBytes
				}
			}
			sim.SuperTotalBytes = totalCap
			sim.SuperUsedAfter = used
			sim.SuperFreeAfter = totalCap - used
			sim.DeltaBytes = repackedSz - sim.OriginalBytes
			sim.WillOverflow = totalCap > 0 && used > totalCap
			sim.RecommendErofs = sim.WillOverflow || sim.SuperFreeAfter < (64<<20)
		}
	}
	if sim.WillOverflow {
		sim.Summary = fmt.Sprintf("⚠️ 放入 super.img 将超限 %s！建议改用 EROFS lz4hc,4 或精简预装。",
			sysinfo.FormatBytesHuman(uint64(-sim.SuperFreeAfter)))
	} else if sim.SuperTotalBytes > 0 {
		sim.Summary = fmt.Sprintf("预演通过：放入 super.img 后剩余 %s（分区变化 %+d B）",
			sysinfo.FormatBytesHuman(uint64(max(int64(0), sim.SuperFreeAfter))), sim.DeltaBytes)
	} else {
		sim.Summary = fmt.Sprintf("新镜像逻辑体积：%s（选择 super.img 后可预演总容量）", sysinfo.FormatBytesHuman(uint64(max(int64(0), repackedSz))))
	}
	return okResp(sim)
}

// ===== B2: Cross-FS Auto fstab Fix =====

type CrossFSFstabFixResult struct {
	FstabRootDir string   `json:"fstabRootDir"`
	MatchedFiles []string `json:"matchedFiles"`
	ChangedLines int      `json:"changedLines"`
	Applied      bool     `json:"applied"`
	Summary      string   `json:"summary"`
}

func (s *Service) AutoFixCrossFSFstab(fstabRootDir, partitionName, targetFS string, apply bool) Response[CrossFSFstabFixResult] {
	if strings.TrimSpace(fstabRootDir) == "" {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的 vendor_boot 或 vendor 目录以扫描 fstab。", ""))
	}
	targetFS = strings.ToLower(strings.TrimSpace(targetFS))
	fromFS := "erofs"
	if targetFS == "erofs" {
		fromFS = "ext4"
	} else if targetFS != "ext4" {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "目标文件系统仅支持 ext4 或 erofs。", targetFS))
	}
	files, err := bootimg.ScanFstabFiles(fstabRootDir)
	if err != nil {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", err)
	}
	if len(files) == 0 {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", apperr.New(apperr.CodeFileNotFound, "在指定目录中未扫描到任何 fstab 文件。", fstabRootDir))
	}
	res := CrossFSFstabFixResult{
		FstabRootDir: fstabRootDir,
		MatchedFiles: []string{},
		Applied:      apply,
	}
	mountTarget := "/" + strings.TrimPrefix(strings.ToLower(strings.TrimSpace(partitionName)), "/")
	for _, f := range files {
		res.MatchedFiles = append(res.MatchedFiles, f.RelPath)
		if apply {
			opts := bootimg.FstabPatchOptions{
				ConvertFsFrom: fromFS,
				ConvertFsTo:   targetFS,
			}
			if mountTarget != "/" {
				opts.TargetMountPoints = []string{mountTarget}
			}
			pRes, pErr := bootimg.PatchFstabFile(fstabRootDir, f.RelPath, opts)
			if pErr == nil {
				res.ChangedLines += pRes.ChangedLines
			}
		}
	}
	if apply {
		res.Summary = fmt.Sprintf("已联动修补 %d 个 fstab 文件（%s → %s，共更新 %d 行，原文件已生成 .bak）",
			len(res.MatchedFiles), fromFS, targetFS, res.ChangedLines)
	} else {
		res.Summary = fmt.Sprintf("检测到 %d 个 fstab 文件可联动同步 %s → %s（%s）",
			len(res.MatchedFiles), fromFS, targetFS, strings.Join(res.MatchedFiles, ", "))
	}
	return okResp(res)
}

// ===== B3 / B4 / B5: External WorkTree Diff, Boot .ko Modules, DTBO Inspect =====

func (s *Service) DiffWorkTreeExternalChanges(workTree string) Response[imgengine.ExternalWorkTreeDiffReport] {
	proj, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[imgengine.ExternalWorkTreeDiffReport](s.logger, "imgengine", err)
	}
	rep, err := imgengine.DiffWorkTreeExternal(proj.WorkTree, proj.ContextDir)
	if err != nil {
		return errResp[imgengine.ExternalWorkTreeDiffReport](s.logger, "imgengine", err)
	}
	return okResp(rep)
}

func (s *Service) InspectBootModules(workDir, kernelBanner string) Response[imgengine.BootModulesReport] {
	rep, err := imgengine.InspectBootKernelModules(workDir, kernelBanner)
	if err != nil {
		return errResp[imgengine.BootModulesReport](s.logger, "boot", err)
	}
	return okResp(rep)
}

func (s *Service) PickDTBOFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "imgengine", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	p, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择 dtbo.img 进行只读体检",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "DTBO 镜像 (*.img;*.bin)", Pattern: "*.img;*.bin"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "imgengine", err)
	}
	return okResp(p)
}

func (s *Service) InspectDTBOImage(imagePath string) Response[imgengine.DTBOInspection] {
	rep, err := imgengine.InspectDTBO(imagePath)
	if err != nil {
		return errResp[imgengine.DTBOInspection](s.logger, "imgengine", err)
	}
	return okResp(rep)
}

// ===== C1 / C2 / C3 / C4 / C5: Debloat Deps, Prop Presets, BootAnim Builder, Module Tree Preview, Clean Debug =====

func (s *Service) CheckDebloatDependencies(workTree string, selectedRelPaths []string) Response[debloat.DependencyCheckReport] {
	scanRes, err := debloat.ScanWorkTree(context.Background(), workTree, "")
	if err != nil {
		return errResp[debloat.DependencyCheckReport](s.logger, "debloat", err)
	}
	rep := debloat.CheckRemovalDependencies(workTree, selectedRelPaths, scanRes.Apps)
	return okResp(rep)
}

type PropQuickPreset struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Category    string            `json:"category"`
	Description string            `json:"description"`
	Props       map[string]string `json:"props"`
}

func (s *Service) ListPropQuickPresets() Response[[]PropQuickPreset] {
	return okResp([]PropQuickPreset{
		{
			ID:          "high_refresh_unlock",
			Name:        "解锁高刷 / 丝滑帧率提示",
			Category:    "显示与流畅",
			Description: "设置常见高刷与渲染提示属性（实际效果视 ROM 框架而定）",
			Props: map[string]string{
				"ro.surface_flinger.use_content_detection_for_refresh_rate": "false",
				"persist.sys.dfps.level":                                    "120",
			},
		},
		{
			ID:          "disable_log_noise",
			Name:        "降低后台冗余调试日志",
			Category:    "省电与精简",
			Description: "减少开机后无关 debug 日志写入开销",
			Props: map[string]string{
				"profiler.force_disable_ulog":     "1",
				"profiler.force_disable_err_rpt":  "1",
				"logcat.live":                     "disable",
			},
		},
		{
			ID:          "media_vol_steps",
			Name:        "扩展媒体音量调节阶数 (30 级)",
			Category:    "音频与体验",
			Description: "让媒体音量调节更细腻，避免一格太大或太小",
			Props: map[string]string{
				"ro.config.media_vol_steps": "30",
				"ro.config.vc_call_vol_steps": "15",
			},
		},
		{
			ID:          "camera_hal3",
			Name:        "启用 Camera2 API / HAL3 标志",
			Category:    "相机与影像",
			Description: "经典相机 HAL3 启用标志，方便使用第三方谷歌相机",
			Props: map[string]string{
				"persist.camera.HAL3.enabled":        "1",
				"persist.vendor.camera.HAL3.enabled": "1",
			},
		},
	})
}

func (s *Service) PickBootAnimSources() Response[[]string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]string](s.logger, "semantic", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	files, err := wailsruntime.OpenMultipleFilesDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择 1 个 GIF 动图或多张 PNG/JPG 帧图",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "动画与图片 (*.gif;*.png;*.jpg;*.jpeg)", Pattern: "*.gif;*.png;*.jpg;*.jpeg"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[[]string](s.logger, "semantic", err)
	}
	return okResp(files)
}

func (s *Service) BuildBootAnimationZIP(req semantic.BootAnimBuildRequest) Response[semantic.BootAnimBuildResult] {
	if strings.TrimSpace(req.OutputDir) == "" {
		req.OutputDir = s.settingsMgr.Get().Paths.ProjectsDir
	}
	res, err := semantic.BuildBootAnimationZIP(req)
	if err != nil {
		return errResp[semantic.BootAnimBuildResult](s.logger, "semantic", err)
	}
	s.logger.Info("semantic", res.Summary, "zip="+res.ZipPath)
	return okResp(res)
}

type ModuleTreePreview struct {
	ModuleID     string   `json:"moduleId"`
	ZipEntries   []string `json:"zipEntries"`
	Warnings     []string `json:"warnings,omitempty"`
	Summary      string   `json:"summary"`
}

func (s *Service) PreviewUniversalModuleTree(req sysmodule.UniversalModuleRequest) Response[ModuleTreePreview] {
	entries := []string{
		"META-INF/com/google/android/update-binary",
		"META-INF/com/google/android/updater-script",
		"module.prop",
	}
	var warnings []string
	part := strings.Trim(strings.ToLower(strings.TrimSpace(req.Partition)), "/")
	if part == "" {
		part = "system"
	}
	for _, rel := range req.SelectedRelPaths {
		clean := strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(rel)), "/")
		if clean == "" {
			continue
		}
		dest := clean
		if part == "system" {
			if !strings.HasPrefix(dest, "system/") {
				dest = "system/" + dest
			}
		} else {
			if !strings.HasPrefix(dest, "system/") {
				dest = "system/" + part + "/" + strings.TrimPrefix(dest, part+"/")
			}
		}
		if strings.Contains(dest, "system/system/") {
			warnings = append(warnings, "路径可能存在嵌套重复："+dest)
		}
		entries = append(entries, dest)
	}
	if len(req.PropOverrides) > 0 {
		entries = append(entries, fmt.Sprintf("system.prop (%d 条属性)", len(req.PropOverrides)))
	}
	if len(req.ReplacePaths) > 0 {
		entries = append(entries, fmt.Sprintf("customize.sh (REPLACE %d 条挂载目录)", len(req.ReplacePaths)))
	}
	modID := strings.TrimSpace(req.ModuleID)
	if modID == "" {
		modID = "omniforge_module"
	}
	return okResp(ModuleTreePreview{
		ModuleID:   modID,
		ZipEntries: entries,
		Warnings:   warnings,
		Summary:    fmt.Sprintf("预计打包 %d 项内容（%d 项路径风险提示）", len(entries), len(warnings)),
	})
}

func (s *Service) ScanWorkTreeDebugFlags(workTree string) Response[forceadb.DebugCleanReport] {
	rep, err := forceadb.ScanOrCleanDebugFlags(workTree, false)
	if err != nil {
		return errResp[forceadb.DebugCleanReport](s.logger, "forceadb", err)
	}
	return okResp(rep)
}

func (s *Service) CleanWorkTreeDebugFlags(workTree string) Response[forceadb.DebugCleanReport] {
	unlock := s.lockProject(workTree)
	defer unlock()
	rep, err := forceadb.ScanOrCleanDebugFlags(workTree, true)
	if err != nil {
		return errResp[forceadb.DebugCleanReport](s.logger, "forceadb", err)
	}
	s.logger.Info("forceadb", rep.Summary, "workTree="+workTree)
	return okResp(rep)
}

// ===== D1 / D2 / D3: Pre-Flash Health Audit, AVB Partition Size Guard, Batch AVB Chain Sign =====

func (s *Service) RunPreFlashHealthAudit(req preflight.AuditRequest) Response[preflight.AuditReport] {
	rep := preflight.RunAudit(req)
	s.logger.Info("preflight", rep.Summary, fmt.Sprintf("red=%d yellow=%d green=%d", rep.RedCount, rep.YellowCount, rep.GreenCount))
	return okResp(rep)
}

type AVBSizeGuardResult struct {
	OriginalBytes    int64  `json:"originalBytes"`
	ReplacementBytes int64  `json:"replacementBytes"`
	DeltaBytes       int64  `json:"deltaBytes"`
	Oversized        bool   `json:"oversized"`
	Summary          string `json:"summary"`
}

func (s *Service) CheckAVBPartitionSizeGuard(originalImgPath, replacementImgPath string) Response[AVBSizeGuardResult] {
	origInfo, err := os.Stat(originalImgPath)
	if err != nil {
		return errResp[AVBSizeGuardResult](s.logger, "avb", err)
	}
	repInfo, err := os.Stat(replacementImgPath)
	if err != nil {
		return errResp[AVBSizeGuardResult](s.logger, "avb", err)
	}
	origSz := origInfo.Size()
	if sum, e := imgengine.InspectImage(originalImgPath); e == nil && sum.LogicalBytes > 0 {
		origSz = sum.LogicalBytes
	}
	repSz := repInfo.Size()
	if sum, e := imgengine.InspectImage(replacementImgPath); e == nil && sum.LogicalBytes > 0 {
		repSz = sum.LogicalBytes
	}
	delta := repSz - origSz
	over := delta > 0
	summary := fmt.Sprintf("大小校验通过：新镜像 %s ≤ 原分区 %s（差值 %+d B）",
		sysinfo.FormatBytesHuman(uint64(repSz)), sysinfo.FormatBytesHuman(uint64(origSz)), delta)
	if over {
		summary = fmt.Sprintf("⚠️ 严重警告：新镜像比原分区多出 %s！AVB 签名或 fastboot 刷入将失败，请先精简或改用 EROFS lz4hc,4！",
			sysinfo.FormatBytesHuman(uint64(delta)))
	}
	return okResp(AVBSizeGuardResult{
		OriginalBytes:    origSz,
		ReplacementBytes: repSz,
		DeltaBytes:       delta,
		Oversized:        over,
		Summary:          summary,
	})
}

type BatchAVBPartitionUpdate struct {
	Partition       string `json:"partition"`
	ReplacementPath string `json:"replacementPath"`
}

func (s *Service) RunBatchAVBChainSign(vbmetaPath string, updates []BatchAVBPartitionUpdate, keyPath, keySHA256, outputRoot string) Response[string] {
	if strings.TrimSpace(vbmetaPath) == "" || len(updates) == 0 || strings.TrimSpace(keyPath) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "批量链式重签需要指定源 vbmeta.img、至少一个替换分区镜像与 RSA 签名私钥。", ""))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	id, err := s.queue.Submit("avb_batch_sign", fmt.Sprintf("批量更新 vbmeta（%d 分区）", len(updates)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		outDir, _, err := sysinfo.ResolveUniqueOutputPath(filepath.Join(outputRoot, "avb-batch-"+time.Now().Format("20060102-150405")))
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return nil, err
		}
		currentVBMeta := vbmetaPath
		var applied []string
		for i, u := range updates {
			pct := float64(i) / float64(len(updates)) * 90
			rep.Report(pct, fmt.Sprintf("正在更新 %s 哈希描述符（%d/%d）…", u.Partition, i+1, len(updates)))
			stepOut := filepath.Join(outDir, fmt.Sprintf("vbmeta_step_%d.img", i+1))
			if i == len(updates)-1 {
				stepOut = filepath.Join(outDir, filepath.Base(vbmetaPath))
			}
			_, err := avb.SignWithPartitionHash(ctx, currentVBMeta, u.Partition, u.ReplacementPath, keyPath, keySHA256, stepOut, nil)
			if err != nil {
				return nil, err
			}
			currentVBMeta = stepOut
			applied = append(applied, u.Partition)
		}
		// Clean intermediate step files
		for i := 0; i < len(updates)-1; i++ {
			_ = os.Remove(filepath.Join(outDir, fmt.Sprintf("vbmeta_step_%d.img", i+1)))
		}
		rep.Report(100, "批量链式重签完成")
		return map[string]any{
			"outputDir":  outDir,
			"imagePath":  currentVBMeta,
			"partitions": applied,
			"summary":    fmt.Sprintf("已连续更新 %d 个分区摘要并重签 %s", len(applied), filepath.Base(currentVBMeta)),
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

// ===== Helper for tiny JSON persistence under dataRoot =====

func (s *Service) readDataJSON(rel string, dst any) error {
	raw, err := os.ReadFile(filepath.Join(s.dataRoot, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (s *Service) writeDataJSON(rel string, v any) error {
	p := filepath.Join(s.dataRoot, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, raw, 0o644)
}
