package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// ===== E1: Export Privacy-Redacted Help Bundle (Markdown) =====

func (s *Service) ExportRedactedHelpBundleDialog(info *devicelog.DeviceInfo) Response[string] {
	s.devLog.mu.Lock()
	lines := append([]devicelog.ParsedLine(nil), s.devLog.lines...)
	s.devLog.mu.Unlock()
	if len(lines) == 0 {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "当前暂无已抓取或回放的设备日志，请先抓取或加载日志文件。", ""))
	}
	analysis := devicelog.AnalyzeLines(lines)
	md := devicelog.BuildRedactedHelpBundleMarkdown(info, analysis)

	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出脱敏排错求助报告 (Markdown)",
		DefaultFilename: fmt.Sprintf("omniforge-help-bundle-%s.md", time.Now().Format("20060102-150405")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "Markdown (*.md)", Pattern: "*.md"}},
	})
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	if err := os.WriteFile(dst, []byte(md), 0o644); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", "已导出脱敏排错求助报告", "path="+dst)
	return okResp(dst)
}

// ===== E3: Read-Only Pull Device Config for Diff =====

func (s *Service) PullDeviceConfigForDiff(backend, adbPath, serverAddr, serial, remotePath string) Response[string] {
	client := s.newADBClient(backend, adbPath, serverAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	content, err := client.ReadDeviceFileReadOnly(ctx, serial, remotePath)
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	outDir := filepath.Join(s.dataRoot, "device-pulled", time.Now().Format("20060102-150405"))
	rel := strings.TrimLeft(strings.ReplaceAll(remotePath, "\\", "/"), "/")
	dst := filepath.Join(outDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", fmt.Sprintf("已只读拉取实机配置 %s (%d B)", remotePath, len(content)), "dir="+outDir)
	return okResp(outDir)
}

// ===== E4: Saved Wireless ADB History =====

type WirelessADBRecord struct {
	Addr     string `json:"addr"`
	Label    string `json:"label"`
	LastUsed string `json:"lastUsed"`
}

const wirelessADBRelPath = "wireless_adb_history.json"

func (s *Service) ListSavedWirelessADB() Response[[]WirelessADBRecord] {
	var list []WirelessADBRecord
	_ = s.readDataJSON(wirelessADBRelPath, &list)
	if list == nil {
		list = []WirelessADBRecord{}
	}
	return okResp(list)
}

func (s *Service) SaveWirelessADB(addr, label string) Response[[]WirelessADBRecord] {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "请输入无线 ADB 地址（IP:端口）。", ""))
	}
	var list []WirelessADBRecord
	_ = s.readDataJSON(wirelessADBRelPath, &list)
	next := []WirelessADBRecord{{
		Addr:     addr,
		Label:    strings.TrimSpace(label),
		LastUsed: time.Now().Format("2006-01-02 15:04"),
	}}
	for _, it := range list {
		if !strings.EqualFold(it.Addr, addr) {
			next = append(next, it)
		}
		if len(next) >= 12 {
			break
		}
	}
	_ = s.writeDataJSON(wirelessADBRelPath, next)
	return okResp(next)
}

func (s *Service) DeleteWirelessADB(addr string) Response[[]WirelessADBRecord] {
	var list []WirelessADBRecord
	_ = s.readDataJSON(wirelessADBRelPath, &list)
	next := make([]WirelessADBRecord, 0, len(list))
	for _, it := range list {
		if !strings.EqualFold(it.Addr, strings.TrimSpace(addr)) {
			next = append(next, it)
		}
	}
	_ = s.writeDataJSON(wirelessADBRelPath, next)
	return okResp(next)
}

// ===== F2 / F3 / F4 / F5: Porting ELF Deps, Cancel Run, Auto Release Audit, Clone Board =====

func (s *Service) CheckPortingELFDependencies(targetRoot, donorRoot string, specificRelPaths []string) Response[porting.ELFDependencyReport] {
	rep, err := porting.CheckELFDependencies(targetRoot, donorRoot, specificRelPaths)
	if err != nil {
		return errResp[porting.ELFDependencyReport](s.logger, "porting", err)
	}
	s.logger.Info("porting", rep.Summary, "target="+targetRoot)
	return okResp(rep)
}

func (s *Service) CancelPortingRun(boardID string) Response[bool] {
	cancelled := false
	for _, t := range s.queue.List() {
		if (t.Status == taskqueue.StatusRunning || t.Status == taskqueue.StatusQueued) &&
			(t.Kind == "porting_board" || t.Kind == "porting_card") {
			if err := s.queue.Cancel(t.ID); err == nil {
				cancelled = true
			}
		}
	}
	if s.portingStore != nil && strings.TrimSpace(boardID) != "" {
		if b, err := s.portingStore.Get(boardID); err == nil && b.RunState != nil && b.RunState.Running {
			b.RunState.Running = false
			b.RunState.LastMessage = "用户已手动停止执行"
			_, _ = s.portingStore.Save(b)
		}
	}
	return okResp(cancelled)
}

func (s *Service) BuildBoardAutoReleaseAudit(boardID string) Response[string] {
	if s.portingStore == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	b, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	var lines []string
	var risks []string
	for _, c := range b.Cards {
		if !c.Enabled {
			continue
		}
		switch c.Type {
		case porting.CardModifyFilePatch:
			if rules, ok := c.Config["rules"].([]any); ok && len(rules) > 0 {
				lines = append(lines, fmt.Sprintf("- 文件补丁（%s）：应用 %d 条规则", c.Title, len(rules)))
			}
		case porting.CardDecisionProps:
			if items, ok := c.Config["items"].([]any); ok && len(items) > 0 {
				lines = append(lines, fmt.Sprintf("- Prop 合并：核对 %d 项属性差异", len(items)))
			}
		case porting.CardModifyFstab:
			lines = append(lines, fmt.Sprintf("- fstab 修补：去 AVB=%v · 去加密=%v · 转换=%s",
				cfgBool(c.Config, "disableAvb", true), cfgBool(c.Config, "disableEnc", false), firstNonEmptyStr(cfgStr(c.Config, "convertFs"), "不变")))
		case porting.CardModifySELinux:
			if cfgBool(c.Config, "permissive", false) {
				risks = append(risks, "⚠️ 已开启 SELinux Permissive（建议稳定后收紧）")
			}
			if strings.TrimSpace(cfgStr(c.Config, "inlineRules")) != "" {
				lines = append(lines, "- SELinux 策略：已合并内联 AVC allow 规则")
			}
		case porting.CardModifyForceADB:
			risks = append(risks, "⚠️ 看板启用了强开 ADB 调试卡片（公开发布前请务必关闭或清理 ro.adb.secure=0）")
		case porting.CardModifyRoot:
			lines = append(lines, fmt.Sprintf("- 离线 Root 注入：%s", firstNonEmptyStr(cfgStr(c.Config, "provider"), "magisk")))
		}
	}
	var sb strings.Builder
	sb.WriteString("### 看板改动自动汇总\n")
	if len(lines) == 0 {
		sb.WriteString("- 当前已启用基础流程卡片（无额外补丁项）\n")
	} else {
		sb.WriteString(strings.Join(lines, "\n") + "\n")
	}
	if len(risks) > 0 {
		sb.WriteString("\n### 发布前风险提醒\n")
		sb.WriteString(strings.Join(risks, "\n") + "\n")
	}
	return okResp(sb.String())
}

func (s *Service) ClonePortingBoard(boardID, newName string) Response[porting.Board] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	src, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	rec, _ := porting.BuildBoardRecipe(src, src.Author, "")
	cloned := porting.MaterializeRecipeAsBoard(rec)
	if strings.TrimSpace(newName) != "" {
		cloned.Name = strings.TrimSpace(newName)
	} else {
		cloned.Name = src.Name + " (副本)"
	}
	saved, err := s.portingStore.Save(cloned)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	return okResp(saved)
}

// ===== G1 / G2: Drop Recommendations & Batch Multi-Folder Scheme Runner =====

type DropRecommendation struct {
	Path            string   `json:"path"`
	MatchedSchemes  []string `json:"matchedSchemes"`
	SuggestedPlugin string   `json:"suggestedPlugin,omitempty"`
	Reason          string   `json:"reason"`
}

func (s *Service) RecommendForDroppedPath(targetPath string) Response[DropRecommendation] {
	base := strings.ToLower(filepath.Base(targetPath))
	rec := DropRecommendation{
		Path:           targetPath,
		MatchedSchemes: []string{},
	}
	switch {
	case strings.HasSuffix(base, ".tar.md5") || strings.Contains(base, "ap_") || strings.Contains(base, "bl_"):
		rec.SuggestedPlugin = "samsung-odin"
		rec.Reason = "识别为三星 Odin 固件包，推荐使用「厂商插件 → 三星 Odin」体检并自动解压 LZ4。"
	case strings.HasSuffix(base, ".app") || strings.Contains(base, "update.app"):
		rec.SuggestedPlugin = "huawei-updateapp"
		rec.Reason = "识别为华为 UPDATE.APP，推荐使用「厂商插件 → 华为 UPDATE.APP」只读提取分区。"
	case strings.HasSuffix(base, ".ofp") || strings.HasSuffix(base, ".ops") || strings.HasSuffix(base, ".ozip"):
		rec.SuggestedPlugin = "oppo-ofp"
		rec.Reason = "识别为 OPPO / 一加 / 真我加密包，推荐使用「厂商插件 → OPPO OFP/OPS/OZIP」。"
	default:
		if s.schemeStore != nil {
			if entries, err := s.schemeStore.List(); err == nil {
				var feats []string
				if strings.HasSuffix(base, ".zip") {
					feats = append(feats, "payload_zip", "zip")
				} else if strings.HasSuffix(base, ".tgz") || strings.HasSuffix(base, ".tar.gz") {
					feats = append(feats, "fastboot_tgz", "tgz")
				} else if strings.HasSuffix(base, ".bin") {
					feats = append(feats, "payload_bin")
				}
				matchRes := scheme.MatchSchemes(entries, scheme.MatchInput{
					PackageFeatures: feats,
					Model:           base,
				})
				if matchRes.Selected != nil {
					rec.MatchedSchemes = append(rec.MatchedSchemes, matchRes.Selected.Name)
					rec.Reason = fmt.Sprintf("自动命中方案「%s」，可直接一键运行自动化管线。", matchRes.Selected.Name)
				}
			}
		}
		if rec.Reason == "" {
			rec.Reason = "可根据下方快捷动作进入解包、对比或移植看板。"
		}
	}
	return okResp(rec)
}

type SchemeBatchItemResult struct {
	InputPath string `json:"inputPath"`
	Status    string `json:"status"` // succeeded | failed
	Message   string `json:"message"`
	ElapsedMs int64  `json:"elapsedMs"`
}

type SchemeBatchReport struct {
	SchemeID     string                  `json:"schemeId"`
	Total        int                     `json:"total"`
	Succeeded    int                     `json:"succeeded"`
	Failed       int                     `json:"failed"`
	Items        []SchemeBatchItemResult `json:"items"`
	ReportPath   string                  `json:"reportPath"`
}

func (s *Service) PickMultipleSchemeInputs() Response[[]string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]string](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	files, err := wailsruntime.OpenMultipleFilesDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "批量选择多个要执行方案的固件包或镜像",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "固件包与镜像 (*.img;*.tgz;*.tar.gz;*.zip;*.bin)", Pattern: "*.img;*.tgz;*.tar.gz;*.zip;*.bin"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[[]string](s.logger, "scheme", err)
	}
	return okResp(files)
}

func (s *Service) RunSchemeBatchFolders(schemeID string, inputPaths []string, outputRoot string) Response[string] {
	if strings.TrimSpace(schemeID) == "" || len(inputPaths) == 0 {
		return errResp[string](s.logger, "scheme", apperr.New(apperr.CodeInvalidPath, "批量方案执行需要指定方案 ID 与至少 1 个固件输入。", ""))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	id, err := s.queue.Submit("scheme_batch", fmt.Sprintf("批量方案执行（%d 份固件）", len(inputPaths)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		batch := SchemeBatchReport{
			SchemeID: schemeID,
			Total:    len(inputPaths),
			Items:    make([]SchemeBatchItemResult, 0, len(inputPaths)),
		}
		for i, inp := range inputPaths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			t0 := time.Now()
			rep.Report(float64(i)/float64(len(inputPaths))*95, fmt.Sprintf("正在批量执行 (%d/%d)：%s", i+1, len(inputPaths), filepath.Base(inp)))
			entry, getErr := s.schemeStore.Get(schemeID)
			if getErr != nil {
				batch.Failed++
				batch.Items = append(batch.Items, SchemeBatchItemResult{InputPath: inp, Status: "failed", Message: getErr.Error(), ElapsedMs: time.Since(t0).Milliseconds()})
				continue
			}
			dry := scheme.DryRun(entry.Document, scheme.DryRunInput{
				PackagePath: inp,
				OutputDir:   outputRoot,
			})
			if !dry.Valid {
				batch.Failed++
				msg := "方案预检未通过"
				if len(dry.Warnings) > 0 {
					msg = strings.Join(dry.Warnings, "; ")
				}
				batch.Items = append(batch.Items, SchemeBatchItemResult{InputPath: inp, Status: "failed", Message: msg, ElapsedMs: time.Since(t0).Milliseconds()})
				continue
			}
			// Queue real scheme pipeline run for each valid input
			runResp := s.RunSchemePipeline(SchemeRunRequest{
				SchemeID:    schemeID,
				PackagePath: inp,
				OutputRoot:  outputRoot,
			})
			if !runResp.OK {
				batch.Failed++
				msg := "提交失败"
				if runResp.Error != nil {
					msg = runResp.Error.UserMessage
				}
				batch.Items = append(batch.Items, SchemeBatchItemResult{InputPath: inp, Status: "failed", Message: msg, ElapsedMs: time.Since(t0).Milliseconds()})
			} else {
				batch.Succeeded++
				batch.Items = append(batch.Items, SchemeBatchItemResult{
					InputPath: inp,
					Status:    "succeeded",
					Message:   fmt.Sprintf("已提交管线任务 %s（预计 %d 步）", runResp.Data, len(dry.Traces)),
					ElapsedMs: time.Since(t0).Milliseconds(),
				})
			}
		}
		// Save comparative batch markdown report
		repDir := filepath.Join(outputRoot, "scheme-batch-reports")
		_ = os.MkdirAll(repDir, 0o755)
		repPath := filepath.Join(repDir, fmt.Sprintf("batch-%s.md", time.Now().Format("20060102-150405")))
		var sb strings.Builder
		fmt.Fprintf(&sb, "# OmniForge 批量方案执行对照表\n\n- 方案 ID：`%s`\n- 总计：%d · 成功提交：%d · 失败：%d\n\n| 输入 | 状态 | 耗时 | 结果 |\n| --- | --- | --- | --- |\n",
			schemeID, batch.Total, batch.Succeeded, batch.Failed)
		for _, it := range batch.Items {
			fmt.Fprintf(&sb, "| `%s` | %s | %d ms | %s |\n", filepath.Base(it.InputPath), it.Status, it.ElapsedMs, it.Message)
		}
		_ = os.WriteFile(repPath, []byte(sb.String()), 0o644)
		batch.ReportPath = repPath
		rep.Report(100, "批量方案对照表已生成")
		return batch, nil
	})
	if err != nil {
		return errResp[string](s.logger, "scheme", err)
	}
	return okResp(id)
}

// ===== H3 / H4: Archive Intermediate WorkTrees & Recent Files History =====

type WorkspaceArchiveResult struct {
	ArchivedCount int    `json:"archivedCount"`
	FreedBytes    int64  `json:"freedBytes"`
	Summary       string `json:"summary"`
}

func (s *Service) ArchiveWorkspaceWorkTrees(targetPaths []string) Response[WorkspaceArchiveResult] {
	if len(targetPaths) == 0 {
		return errResp[WorkspaceArchiveResult](s.logger, "workspace", apperr.New(apperr.CodeInvalidPath, "请先选择要归档瘦身的工程工作树目录。", ""))
	}
	projectsRoot := filepath.Clean(s.settingsMgr.Get().Paths.ProjectsDir)
	var freed int64
	archived := 0
	for _, raw := range targetPaths {
		clean := filepath.Clean(strings.TrimSpace(raw))
		if clean == "" || !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(projectsRoot)) || strings.EqualFold(clean, projectsRoot) {
			continue
		}
		// Only remove intermediate unpacked `work` / `files` subdirectories while preserving context, outputs & reports!
		workSub := filepath.Join(clean, "work")
		if st, err := os.Stat(workSub); err == nil && st.IsDir() {
			sz := dirSizeBytesSimple(workSub)
			if rmErr := os.RemoveAll(workSub); rmErr == nil {
				freed += sz
				archived++
			}
		}
	}
	res := WorkspaceArchiveResult{
		ArchivedCount: archived,
		FreedBytes:    freed,
		Summary:       fmt.Sprintf("已归档 %d 个工程（清理中间解包工作树，释放 %s；上下文与成品已保留）", archived, sysinfo.FormatBytesHuman(uint64(max(int64(0), freed)))),
	}
	s.logger.Info("workspace", res.Summary, "")
	return okResp(res)
}

func dirSizeBytesSimple(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

type RecentFileItem struct {
	Kind     string `json:"kind"` // archive | image | directory
	Path     string `json:"path"`
	Name     string `json:"name"`
	LastUsed string `json:"lastUsed"`
}

const recentFilesRelPath = "recent_files.json"

func (s *Service) ListRecentFiles() Response[[]RecentFileItem] {
	var list []RecentFileItem
	_ = s.readDataJSON(recentFilesRelPath, &list)
	if list == nil {
		list = []RecentFileItem{}
	}
	return okResp(list)
}

func (s *Service) RecordRecentFile(kind, filePath string) Response[[]RecentFileItem] {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return s.ListRecentFiles()
	}
	var list []RecentFileItem
	_ = s.readDataJSON(recentFilesRelPath, &list)
	next := []RecentFileItem{{
		Kind:     firstNonEmptyStr(kind, "file"),
		Path:     filePath,
		Name:     filepath.Base(filePath),
		LastUsed: time.Now().Format("2006-01-02 15:04"),
	}}
	for _, it := range list {
		if !strings.EqualFold(it.Path, filePath) {
			next = append(next, it)
		}
		if len(next) >= 8 {
			break
		}
	}
	_ = s.writeDataJSON(recentFilesRelPath, next)
	return okResp(next)
}
