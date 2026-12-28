package semantic

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// BootAnimBuildRequest configures building a standard STORE-only bootanimation.zip from GIF or PNG/JPEG frames (C3).
type BootAnimBuildRequest struct {
	SourcePaths []string `json:"sourcePaths"` // 1 animated GIF or N PNG/JPEG frames
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	FPS         int      `json:"fps"`
	LoopForever bool     `json:"loopForever"`
	OutputDir   string   `json:"outputDir"`
	FileName    string   `json:"fileName,omitempty"`
}

// BootAnimBuildResult reports the created bootanimation.zip (strictly zip.Store, method 0).
type BootAnimBuildResult struct {
	ZipPath    string `json:"zipPath"`
	OutputDir  string `json:"outputDir"`
	ZipBytes   int64  `json:"zipBytes"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	FPS        int    `json:"fps"`
	FrameCount int    `json:"frameCount"`
	Summary    string `json:"summary"`
}

// BuildBootAnimationZIP packs an animated GIF or sequence of PNG/JPEG images into a strictly
// uncompressed (zip.Store) Android bootanimation.zip with desc.txt + part0/00001.png... (C3).
func BuildBootAnimationZIP(req BootAnimBuildRequest) (BootAnimBuildResult, error) {
	if len(req.SourcePaths) == 0 {
		return BootAnimBuildResult{}, apperr.New(apperr.CodeInvalidPath, "请至少选择 1 个 GIF 动图或多张 PNG/JPG 帧图。", "")
	}
	if strings.TrimSpace(req.OutputDir) == "" {
		return BootAnimBuildResult{}, apperr.New(apperr.CodeInvalidPath, "生成开机动画需要指定输出目录。", "")
	}
	if req.FPS <= 0 || req.FPS > 120 {
		req.FPS = 30
	}

	var frames [][]byte
	width, height := req.Width, req.Height

	for _, sp := range req.SourcePaths {
		raw, err := os.ReadFile(sp)
		if err != nil {
			return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取素材文件。", sp, err)
		}
		if strings.HasSuffix(strings.ToLower(sp), ".gif") {
			g, gErr := gif.DecodeAll(bytes.NewReader(raw))
			if gErr != nil || len(g.Image) == 0 {
				return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法解码 GIF 动图帧。", sp, gErr)
			}
			if width <= 0 || height <= 0 {
				width = g.Config.Width
				height = g.Config.Height
			}
			for _, palImg := range g.Image {
				var buf bytes.Buffer
				if err := png.Encode(&buf, palImg); err != nil {
					return BootAnimBuildResult{}, err
				}
				frames = append(frames, buf.Bytes())
				if len(frames) >= 600 {
					break
				}
			}
			continue
		}

		img, _, decErr := image.Decode(bytes.NewReader(raw))
		if decErr != nil {
			return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "不支持的图片格式（请使用 PNG / JPG / GIF）。", sp, decErr)
		}
		if width <= 0 || height <= 0 {
			b := img.Bounds()
			width = b.Dx()
			height = b.Dy()
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return BootAnimBuildResult{}, err
		}
		frames = append(frames, buf.Bytes())
	}

	if len(frames) == 0 {
		return BootAnimBuildResult{}, apperr.New(apperr.CodeCorruptedInput, "未解析到任何有效动画帧。", "")
	}
	if width <= 0 {
		width = 1080
	}
	if height <= 0 {
		height = 2400
	}

	if err := os.MkdirAll(req.OutputDir, 0o755); err != nil {
		return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建输出目录。", req.OutputDir, err)
	}
	fname := strings.TrimSpace(req.FileName)
	if fname == "" {
		fname = fmt.Sprintf("bootanimation_%s.zip", time.Now().Format("20060102_150405"))
	}
	if !strings.HasSuffix(strings.ToLower(fname), ".zip") {
		fname += ".zip"
	}
	outZip, _, err := sysinfo.ResolveUniqueOutputPath(filepath.Join(req.OutputDir, fname))
	if err != nil {
		return BootAnimBuildResult{}, err
	}

	f, err := os.OpenFile(outZip, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return BootAnimBuildResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 bootanimation.zip。", outZip, err)
	}
	zw := zip.NewWriter(f)

	writeStore := func(name string, data []byte) error {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Store, // Android bootanimation REQUIRES STORE (uncompressed)!
		}
		hdr.SetModTime(time.Now())
		w, wErr := zw.CreateHeader(hdr)
		if wErr != nil {
			return wErr
		}
		_, wErr = w.Write(data)
		return wErr
	}

	loopCount := 1
	if req.LoopForever {
		loopCount = 0
	}
	desc := fmt.Sprintf("%d %d %d\np %d 0 part0\n", width, height, req.FPS, loopCount)
	if err := writeStore("desc.txt", []byte(desc)); err != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(outZip)
		return BootAnimBuildResult{}, err
	}
	for i, pngBytes := range frames {
		name := fmt.Sprintf("part0/%05d.png", i+1)
		if err := writeStore(name, pngBytes); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outZip)
			return BootAnimBuildResult{}, err
		}
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outZip)
		return BootAnimBuildResult{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outZip)
		return BootAnimBuildResult{}, err
	}

	st, _ := os.Stat(outZip)
	return BootAnimBuildResult{
		ZipPath:    outZip,
		OutputDir:  filepath.Dir(outZip),
		ZipBytes:   st.Size(),
		Width:      width,
		Height:     height,
		FPS:        req.FPS,
		FrameCount: len(frames),
		Summary:    fmt.Sprintf("已生成标准 STORE 无压缩开机动画（%dx%d · %d FPS · %d 帧）", width, height, req.FPS, len(frames)),
	}, nil
}
