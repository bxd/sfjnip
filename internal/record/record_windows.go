package record

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"io"
	"log"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/image/draw"

	"fluidsnip/internal/capture"
)

// hideWindow prevents the ffmpeg console window from flashing (set on Windows).
var hideWindow = func(*exec.Cmd) {}

// run drives the capture loop and hands frames to the encoder goroutine.
func (s *Session) run() {
	res, err := s.encode()
	s.done <- sessionEnd{result: res, err: err}
}

// captureFrames grabs frames until finish/cancel, feeding each frame
// to emit (non-blocking; a slow encoder drops frames to stay real-time) and
// keeping in-memory copies for the fallback path.
func (s *Session) captureFrames(emit func(Frame), keep bool, cancelled <-chan struct{}) (kept []Frame, frames int, duration float64, cancelledOut bool) {
	start := time.Now()
	interval := time.Second / time.Duration(s.params.FPS)
	tick := time.NewTicker(interval)
	defer tick.Stop()

	for {
		select {
		case <-cancelled:
			return kept, frames, duration, true
		case <-s.finishCh:
			return kept, frames, duration, false
		case <-tick.C:
		}
		offset := time.Since(start)
		img, err := s.capturer.Capture(s.params.Region)
		if err != nil {
			continue // transient GDI failure: skip this frame
		}
		frames++
		duration = offset.Seconds()
		s.mu.Lock()
		s.progress = Progress{Seconds: offset.Seconds(), Frames: frames}
		s.mu.Unlock()
		f := Frame{Offset: offset, Img: img}
		if emit != nil {
			emit(f)
		}
		if keep {
			kept = append(kept, f)
		}
	}
}

// encode chooses the encoder and runs it to completion.
func (s *Session) encode() (res *Result, err error) {
	cancelled := s.cancelCh
	if s.params.FFmpeg != "" {
		return s.encodeFFmpeg(cancelled)
	}
	return s.encodeFallback(cancelled)
}

// encodeFFmpeg pipes raw BGRA frames into ffmpeg, producing MP4 or GIF.
// With params.Audio and MP4 output, system audio (WASAPI loopback) is
// captured through a named pipe and muxed as a second input.
func (s *Session) encodeFFmpeg(cancelled <-chan struct{}) (*Result, error) {
	out, err := s.tempFile(s.params.Format)
	if err != nil {
		return nil, err
	}

	// Bring up the loopback capture first: its mix format shapes the args,
	// and its pipe must exist before ffmpeg opens the input.
	var audio *systemAudio
	var pipeName string
	if s.params.Audio && s.params.Format == "mp4" {
		if a, err := newSystemAudio(); err == nil {
			pipeName = audioPipeName()
			if perr := a.makePipe(pipeName); perr == nil {
				audio = a
			} else {
				log.Printf("sfjnip: 音频管道创建失败，本次无声: %v", perr)
				a.stop()
			}
		} else {
			log.Printf("sfjnip: 系统声音初始化失败，本次无声: %v", err)
		} // nil on failure: record video-only, never abort
	}

	var args []string
	frameFmt := []string{"-f", "rawvideo", "-pix_fmt", "bgra",
		"-video_size", fmt.Sprintf("%dx%d", s.params.Region.W, s.params.Region.H),
		"-framerate", fmt.Sprint(s.params.FPS), "-i", "pipe:0"}
	format := s.params.Format
	if format == "gif" {
		args = append([]string{"-y"},
			frameFmt...,
		)
		args = append(args,
			"-vf", fmt.Sprintf("fps=%d,scale=%d:-2:flags=lanczos,split[s0][s1];[s0]palettegen=stats_mode=diff[p];[s1][p]paletteuse=dither=bayer:bayer_scale=3",
				s.params.FPS, gifMaxWidth(s.params.Region.W)),
			"-loop", "0", out)
	} else {
		args = append([]string{"-y"}, frameFmt...)
		if audio != nil {
			args = append(args, audio.inputArgs(pipeName)...)
			args = append(args, "-map", "0:v:0", "-map", "1:a:0",
				"-c:a", "aac", "-b:a", "128k", "-shortest")
		}
		args = append(args,
			"-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2",
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
			"-pix_fmt", "yuv420p", "-movflags", "+faststart", out)
	}

	cmd, stdin, err := startFFmpeg(s.params.FFmpeg, args)
	if err != nil {
		if audio != nil {
			audio.stop()
		}
		return nil, err
	}
	if audio != nil {
		if aerr := audio.startCapture(cancelled); aerr != nil {
			audio = nil // degrade to silent video; keep the recording going
		}
	}
	defer func() {
		if audio != nil {
			audio.stop()
		}
	}()

	var doneErr error
	encodeDone := make(chan error, 1)
	go func() { encodeDone <- cmd.Wait() }()

	need := s.params.Region.W * s.params.Region.H * 4
	var frames int
	var duration float64
	var wasCancelled bool
	if grabber, ok := s.capturer.(capture.FrameGrabber); ok {
		// Zero-allocation path: BGRA frames stream straight from a reused
		// GDI bitmap into the pipe. A full-screen frame is ~30MB, so a
		// per-frame allocation would balloon the heap within seconds.
		buf := make([]byte, need)
		defer grabber.Close()
		frames, duration, wasCancelled, doneErr = s.streamFrames(stdin, buf, grabber, cancelled)
	} else {
		var fframes int
		_, fframes, duration, wasCancelled = s.captureFrames(
			func(f Frame) {
				if doneErr != nil {
					return
				}
				if _, werr := stdin.Write(bgraOf(f.Img, s.params.Region.W, s.params.Region.H)); werr != nil {
					doneErr = werr
				}
			},
			false, cancelled)
		frames = fframes
	}

	stdin.Close()
	werr := <-encodeDone
	if wasCancelled {
		os.Remove(out)
		return &Result{Cancelled: true, Count: frames}, nil
	}
	if doneErr != nil {
		return nil, fmt.Errorf("%w", doneErr)
	}
	if werr != nil {
		return nil, fmt.Errorf("ffmpeg 编码失败: %w: %s", werr, ffmpegError())
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 {
		return nil, errors.New("ffmpeg 未产出文件")
	}
	return &Result{
		Path: out, Format: format, Temp: true,
		Width: s.params.Region.W, Height: s.params.Region.H,
		Count: frames, Duration: duration,
	}, nil
}

// streamFrames is the capture loop for the pipe encoder. Each tick it grabs
// a BGRA frame into the reused buffer and writes it to w; the pipe write
// itself is the back-pressure (a slow encoder simply lowers the effective
// fps instead of growing memory).
func (s *Session) streamFrames(w io.Writer, buf []byte, grabber capture.FrameGrabber, cancelled <-chan struct{}) (frames int, duration float64, wasCancelled bool, writeErr error) {
	start := time.Now()
	interval := time.Second / time.Duration(s.params.FPS)
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-cancelled:
			return frames, duration, true, writeErr
		case <-s.finishCh:
			return frames, duration, false, writeErr
		case <-tick.C:
		}
		offset := time.Since(start)
		if err := grabber.CaptureBGRA(s.params.Region, buf); err != nil {
			continue // transient GDI failure: skip this frame
		}
		frames++
		duration = offset.Seconds()
		s.mu.Lock()
		s.progress = Progress{Seconds: offset.Seconds(), Frames: frames}
		s.mu.Unlock()
		if _, err := w.Write(buf[:len(buf)]); err != nil {
			// The pipe broke: either ffmpeg exited (its stderr tail explains
			// why) or Stop closed stdin mid-write (harmless, happens on the
			// race between a huge blocked write and the finished signal).
			if closed, ok := err.(*os.PathError); ok && closed.Err == os.ErrClosed {
				return frames, offset.Seconds(), false, nil
			}
			return frames, offset.Seconds(), false, fmt.Errorf("写帧失败: %w: %s", err, ffmpegError())
		}
	}
}

// encodeFallback is the no-ffmpeg path: in-memory frames, stdlib GIF.
func (s *Session) encodeFallback(cancelled <-chan struct{}) (*Result, error) {
	kept, _, duration, wasCancelled := s.captureFrames(nil, true, cancelled)
	if wasCancelled {
		return &Result{Cancelled: true}, nil
	}
	if len(kept) == 0 {
		return nil, errors.New("没有捕获到任何帧")
	}

	out, err := s.tempFile("gif")
	if err != nil {
		return nil, err
	}

	const maxW = 800
	w := kept[0].Img.Bounds().Dx()
	scale := 1.0
	if w > maxW {
		scale = float64(maxW) / float64(w)
	}
	delay := 100 / s.params.FPS
	if delay < 2 {
		delay = 2
	}

	// One fixed palette for every frame keeps colors stable across frames.
	pal, lut := makeGIFQuantizer()

	g := &gif.GIF{}
	for _, f := range kept {
		src := f.Img
		if scale < 1 {
			dw, dh := int(float64(src.Bounds().Dx())*scale), int(float64(src.Bounds().Dy())*scale)
			dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
			src = dst
		}
		g.Image = append(g.Image, pal(src, lut))
		g.Delay = append(g.Delay, delay)
	}
	g.LoopCount = 0 // loop forever

	fh, err := os.Create(out)
	if err != nil {
		return nil, err
	}
	if err := gif.EncodeAll(fh, g); err != nil {
		fh.Close()
		return nil, err
	}
	fh.Close()

	b := kept[0].Img.Bounds()
	return &Result{
		Path: out, Format: "gif", Temp: true,
		Width: b.Dx(), Height: b.Dy(),
		Count: len(kept), Duration: duration,
		Frames: kept,
	}, nil
}

func gifMaxWidth(w int) int {
	if w > 800 {
		return 800
	}
	return w
}

// makeGIFQuantizer builds a fixed RGB-cube palette (6×7×6 = 252 colors) plus a
// 5-bit-per-channel lookup table, so the no-ffmpeg GIF fallback quantizes
// frames quickly with stable colors across the whole animation.
func makeGIFQuantizer() (func(*image.RGBA, *[32][32][32]uint8) *image.Paletted, *[32][32][32]uint8) {
	var lut [32][32][32]uint8
	var palette color.Palette
	for r := 0; r < 6; r++ {
		for g := 0; g < 7; g++ {
			for b := 0; b < 6; b++ {
				palette = append(palette, color.RGBA{R: uint8(r * 51), G: uint8(g * 42), B: uint8(b * 51), A: 255})
			}
		}
	}
	for ri := 0; ri < 32; ri++ {
		r := ri * 255 / 31
		for gi := 0; gi < 32; gi++ {
			g := gi * 255 / 31
			for bi := 0; bi < 32; bi++ {
				b := bi * 255 / 31
				best, bestD := 0, 1<<30
				for i := range palette {
					c := palette[i].(color.RGBA)
					dr, dg, db := int(c.R)-r, int(c.G)-g, int(c.B)-b
					if d := dr*dr + dg*dg + db*db; d < bestD {
						best, bestD = i, d
					}
				}
				lut[ri][gi][bi] = uint8(best)
			}
		}
	}
	quantize := func(src *image.RGBA, table *[32][32][32]uint8) *image.Paletted {
		b := src.Bounds()
		out := image.NewPaletted(b, palette)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			row := src.Pix[(y-b.Min.Y)*src.Stride:]
			dst := out.Pix[(y-b.Min.Y)*out.Stride:]
			for x := 0; x < b.Dx(); x++ {
				p := row[x*4 : x*4+3]
				dst[x] = table[p[0]>>3][p[1]>>3][p[2]>>3]
			}
		}
		return out
	}
	return quantize, &lut
}

// startFFmpeg launches ffmpeg with a hidden console window.
func startFFmpeg(exe string, args []string) (*exec.Cmd, io.WriteCloser, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stderr = &stderrBuf
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, nil, fmt.Errorf("启动 ffmpeg 失败: %w", err)
	}
	return cmd, stdin, nil
}

// stderrBuf collects ffmpeg diagnostics for the failure message.
var stderrBuf strings.Builder

// ffmpegError returns the collected ffmpeg stderr tail.
func ffmpegError() string {
	s := stderrBuf.String()
	stderrBuf.Reset()
	if len(s) > 300 {
		s = s[len(s)-300:]
	}
	return s
}

// bgraOf returns the raw BGRA bytes of img, padded to width×height.
func bgraOf(img *image.RGBA, w, h int) []byte {
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+w*4]
		d := out[y*w*4 : (y+1)*w*4]
		for x := 0; x < w; x++ {
			d[x*4] = row[x*4+2]
			d[x*4+1] = row[x*4+1]
			d[x*4+2] = row[x*4]
			d[x*4+3] = 255
		}
	}
	return out
}

// tempFile returns a unique in-progress output path inside the session's
// cache directory (the configured auto-save directory), creating it first.
func (s *Session) tempFile(ext string) (string, error) {
	dir := s.params.CacheDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("sfjnip-rec-%d-%d.%s", time.Now().UnixMilli(), rand.Intn(9999), ext)
	return filepath.Join(dir, name), nil
}

// EncodeGIFFrames re-encodes a trimmed subset of captured frames as an
// animated GIF — the post-processing path when ffmpeg is unavailable.
func EncodeGIFFrames(frames []Frame, fps int, startSec, endSec float64, maxWidth int, out string) error {
	keeps := [][2]float64{{startSec, endSec}}
	return EncodeGIFIntervals(frames, keeps, fps, maxWidth, out)
}

// EncodeGIFIntervals renders the frames falling inside any of the given
// time intervals into a single animated GIF (used by the frame editor to
// drop ranges from the middle).
func EncodeGIFIntervals(frames []Frame, keeps [][2]float64, fps int, maxWidth int, out string) error {
	if len(frames) == 0 {
		return errors.New("没有帧可编码")
	}
	if fps < 2 || fps > 30 {
		fps = 10
	}
	var sel []Frame
	for _, k := range keeps {
		start := time.Duration(k[0] * float64(time.Second))
		end := time.Duration(k[1] * float64(time.Second))
		for _, f := range frames {
			if f.Offset >= start && f.Offset <= end {
				sel = append(sel, f)
			}
		}
	}
	if len(sel) == 0 {
		return errors.New("保留区间内没有帧")
	}
	return encodeGIFSelection(sel, frames, fps, maxWidth, out)
}

// encodeGIFSelection quantizes and writes the selected frames as a GIF.
func encodeGIFSelection(sel []Frame, all []Frame, fps, maxWidth int, out string) error {
	if maxWidth < 64 || maxWidth > sel[0].Img.Bounds().Dx() {
		maxWidth = sel[0].Img.Bounds().Dx()
	}
	scale := float64(maxWidth) / float64(sel[0].Img.Bounds().Dx())

	// Even fps decimation to hit the requested output fps.
	srcFPS := float64(len(all)) / all[len(all)-1].Offset.Seconds()
	step := 1
	if srcFPS > float64(fps) {
		step = int(srcFPS / float64(fps))
		if step < 1 {
			step = 1
		}
	}

	delay := 100 / fps
	if delay < 2 {
		delay = 2
	}
	quantize, lut := makeGIFQuantizer()

	g := &gif.GIF{}
	for i := 0; i < len(sel); i += step {
		src := sel[i].Img
		if scale < 1 {
			dw := maxWidth
			dh := int(float64(src.Bounds().Dy()) * scale)
			dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
			src = dst
		}
		g.Image = append(g.Image, quantize(src, lut))
		g.Delay = append(g.Delay, delay)
	}
	g.LoopCount = 0
	fh, err := os.Create(out)
	if err != nil {
		return err
	}
	defer fh.Close()
	return gif.EncodeAll(fh, g)
}

// ExtractFrameAt returns the frame closest to the requested time.
func ExtractFrameAt(frames []Frame, seconds float64) *image.RGBA {
	if len(frames) == 0 {
		return nil
	}
	want := time.Duration(seconds * float64(time.Second))
	best := frames[0]
	bestD := want - frames[0].Offset
	if bestD < 0 {
		bestD = -bestD
	}
	for _, f := range frames[1:] {
		d := f.Offset - want
		if d < 0 {
			d = -d
		}
		if d < bestD {
			best, bestD = f, d
		}
	}
	return best.Img
}

// ExtractFirstFrame returns the first captured frame.
func ExtractFirstFrame(frames []Frame) *image.RGBA {
	if len(frames) == 0 {
		return nil
	}
	return frames[0].Img
}
