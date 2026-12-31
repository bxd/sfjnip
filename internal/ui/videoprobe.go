package ui

// Local-file probing for the editor's open-file entry: ffprobe beside the
// resolved ffmpeg reports geometry, duration and frame rate without decoding
// anything. The editor already requires ffmpeg for preview/export, so the
// probe never adds a new external dependency.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"fluidsnip/internal/ffmpeg"
)

// videoMeta is the subset of stream/container info the editor needs.
type videoMeta struct {
	Format   string
	Width    int
	Height   int
	Duration float64 // seconds
	FPS      float64 // average frame rate; 0 when unknown
}

// probeVideo inspects a media file: ffprobe first (exact JSON metadata),
// falling back to parsing `ffmpeg -i`'s banner when ffprobe is not shipped
// next to ffmpeg — which is common in trimmed distributions.
func probeVideo(configured, path string) (videoMeta, error) {
	if exe, err := ffprobePath(configured); err == nil {
		if m, perr := probeWithFFprobe(exe, path); perr == nil {
			return m, nil
		}
	}
	ff := ffmpeg.Resolve(configured)
	if ff == "" {
		return videoMeta{}, errors.New("未找到 ffmpeg，无法读取视频信息")
	}
	return probeByFFmpeg(ff, path)
}

// probeWithFFprobe asks ffprobe for the first video stream's metadata.
func probeWithFFprobe(exe, path string) (videoMeta, error) {
	cmd := exec.Command(exe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,avg_frame_rate,duration",
		"-show_entries", "format=format_name,duration",
		"-of", "json", path)
	hideExecWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return videoMeta{}, fmt.Errorf("ffprobe 失败: %w", err)
	}
	var doc struct {
		Streams []struct {
			Width        int
			Height       int
			AvgFrameRate string
			Duration     string
		}
		Format struct {
			FormatName string
			Duration   string
		}
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return videoMeta{}, fmt.Errorf("ffprobe 输出解析失败: %w", err)
	}
	if len(doc.Streams) == 0 {
		return videoMeta{}, errors.New("文件中没有视频流")
	}
	st := doc.Streams[0]
	dur := decNum(doc.Format.Duration)
	if dur <= 0 {
		dur = decNum(st.Duration) // some containers only carry stream duration
	}
	if dur <= 0 {
		return videoMeta{}, errors.New("无法读取视频时长")
	}
	return videoMeta{
		Format:   doc.Format.FormatName,
		Width:    st.Width,
		Height:   st.Height,
		Duration: dur,
		FPS:      decRate(st.AvgFrameRate),
	}, nil
}

// ffprobePath mirrors the ffmpeg lookup: beside the resolved ffmpeg (or in its
// bin subdirectory), then the system PATH.
func ffprobePath(configured string) (string, error) {
	if ff := ffmpeg.Resolve(configured); ff != "" {
		dir := filepath.Dir(ff)
		for _, p := range []string{
			filepath.Join(dir, "ffprobe.exe"),
			filepath.Join(dir, "bin", "ffprobe.exe"),
		} {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	if p, err := exec.LookPath("ffprobe"); err == nil {
		return p, nil
	}
	return "", errors.New("未找到 ffprobe（通常与 ffmpeg 在同一目录）")
}

// decNum parses a decimal string, 0 on anything unparsable.
func decNum(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

// decRate parses ffmpeg's "num/den" rate notation, 0 when unknown.
func decRate(s string) float64 {
	num, den, ok := strings.Cut(s, "/")
	if !ok {
		return decNum(s)
	}
	d := decNum(den)
	if d == 0 {
		return 0
	}
	return decNum(num) / d
}

// Banner-parsing regexes for the ffmpeg -i fallback. dimsRe requires a leading
// space so "0x31637631"-style hex codec tags never match.
var (
	bannerDurationRe = regexp.MustCompile(`Duration:\s*(\d+):(\d+):([\d.]+)`)
	bannerDimsRe     = regexp.MustCompile(` (\d{2,5})x(\d{2,5})[,\s\[]`)
	bannerFPSRe      = regexp.MustCompile(`(\d+(?:\.\d+)?) fps`)
)

// probeByFFmpeg reads `ffmpeg -i`'s banner. ffmpeg exits non-zero without an
// output file, so the exit code is deliberately ignored — the banner is the
// data.
func probeByFFmpeg(ff, path string) (videoMeta, error) {
	cmd := exec.Command(ff, "-hide_banner", "-i", path)
	hideExecWindow(cmd)
	out, _ := cmd.CombinedOutput()
	text := string(out)

	var m videoMeta
	if r := bannerDurationRe.FindStringSubmatch(text); r != nil {
		h, _ := strconv.Atoi(r[1])
		min, _ := strconv.Atoi(r[2])
		m.Duration = float64(h)*3600 + float64(min)*60 + decNum(r[3])
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "Video:") {
			continue
		}
		if r := bannerDimsRe.FindStringSubmatch(line); r != nil {
			m.Width, _ = strconv.Atoi(r[1])
			m.Height, _ = strconv.Atoi(r[2])
		}
		if r := bannerFPSRe.FindStringSubmatch(line); r != nil {
			m.FPS = decNum(r[1])
		}
		break
	}
	if m.Duration <= 0 {
		return videoMeta{}, errors.New("无法读取视频时长（文件损坏或不是视频）")
	}
	if m.Width == 0 || m.Height == 0 {
		return videoMeta{}, errors.New("无法读取视频分辨率")
	}
	return m, nil
}
