package utils

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"github.com/rroy233/StickerDownloader/config"
	"gopkg.in/rroy233/logger.v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type ConvertTask struct {
	//Input file for converting
	InputFilePath string

	//Input file extension
	//support: webp,webm,tgs
	InputExtension string

	//Output file for converting
	OutputFilePath string
}

func (task *ConvertTask) Run(ctx context.Context) error {
	var cmd *exec.Cmd
	if task.InputExtension == "tgs" {
		if config.Get().General.SupportTGSFile == false {
			return errors.New("SupportTGSFile is disabled")
		}
		//tgs gzip decode
		if err := task.tgsDecode(); err != nil {
			return err
		}
		//rename to xxx.tgs.json
		if err := os.Rename(task.InputFilePath, task.InputFilePath+".json"); err != nil {
			return err
		}
		task.InputFilePath = task.InputFilePath + ".json"
		//handle it to rlottie
		cmd = exec.CommandContext(ctx, rlottieExcutablePath, strings.Split(fmt.Sprintf("%s 200x200", task.InputFilePath), " ")...)
		//remember to delete xxx.tgs.json
		defer func() {
			if err := os.Remove(task.InputFilePath); err != nil {
				logger.Warn.Println("failed to remove", task.InputFilePath)
			}
		}()
	} else {
		args := []string{"-y"}
		if task.InputExtension == "webm" {
			// WebM 的 alpha 存在 BlockAdditional 里，ffmpeg 内置的 vp9 解码器不输出 alpha 平面
			// （日志里 Input 显示 pix_fmt=yuv420p），必须交给 libvpx-vp9 解码才能拿到透明通道。
			args = append(args, "-c:v", "libvpx-vp9")
		}
		args = append(args, "-i", task.InputFilePath)
		if strings.HasSuffix(task.OutputFilePath, ".gif") {
			// GIF 只支持调色板，默认的 rgb8/bgr8 会把 alpha 整个丢掉；
			// 必须 reserve_transparent，否则透明区域会被填成实色（白边/黑边）。
			args = append(args, "-filter_complex",
				"[0:v]scale=-1:-1,split[a][b];[a]palettegen=reserve_transparent=1:stats_mode=full[p];[b][p]paletteuse=alpha_threshold=128")
		} else {
			// 输出 png：保留 rgba，单帧即可（video 表情常见 1 帧 1fps）
			args = append(args, "-vf", "scale=-1:-1", "-frames:v", "1")
		}
		args = append(args, "-r", "20", task.OutputFilePath)
		cmd = exec.CommandContext(ctx, ffmpegExecutablePath, args...)
	}

	cmd.Stderr = logWriter{}

	err := cmd.Run()
	if err != nil {
		return err
	}

	//postprocessing
	if task.InputExtension == "tgs" {
		//mv to OutputFilePath
		err = os.Rename(task.InputFilePath+".gif", task.OutputFilePath)
		if err != nil {
			return err
		}
	}

	return err
}

type logWriter struct{}

func (w logWriter) Write(p []byte) (n int, err error) {
	logger.Error.Println("[ConvertTask]" + string(p))
	return len(p), nil
}

func getRlottieFilename() string {
	exeSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
	}
	return fmt.Sprintf("lottie2gif" + exeSuffix)
}

func getFfmpegFilename(simplify bool) string {
	exeSuffix := ""

	if simplify == false {
		exeSuffix += fmt.Sprintf("-%s-%s", runtime.GOOS, runtime.GOARCH)
	}

	//windows
	if runtime.GOOS == "windows" {
		exeSuffix += ".exe"
	}

	return "ffmpeg" + exeSuffix
}

func (task *ConvertTask) tgsDecode() error {
	file, err := os.OpenFile(task.InputFilePath, os.O_RDWR, 0755)
	if err != nil {
		return err
	}
	defer file.Close()

	r, err := gzip.NewReader(file)
	if err != nil {
		return err
	}

	buff := bytes.Buffer{}
	if _, err = buff.ReadFrom(r); err != nil {
		return err
	}

	_ = file.Truncate(0)
	file.Seek(0, 0)
	if _, err = file.Write(buff.Bytes()); err != nil {
		return err
	}

	return nil
}

// findFFprobe 找到与 ffmpeg 配套的 ffprobe
func findFFprobe() string {
	if p, err := exec.LookPath("ffprobe"); err == nil {
		return p
	}
	cand := filepath.Join(filepath.Dir(ffmpegExecutablePath), "ffprobe")
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	return ""
}

// IsSingleFrame 判断视频是否只有一帧。
// Telegram 的 video 表情很多是 1 帧 / 1fps，看起来就是静态图，
// 这种转成 GIF 只会丢透明，应该直接输出 PNG。
func IsSingleFrame(path string) bool {
	probe := findFFprobe()
	if probe == "" {
		return false
	}
	out, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0", "-count_frames",
		"-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", path).Output()
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(strings.Trim(string(out), ",")))
	if err != nil {
		return false
	}
	return n == 1
}
