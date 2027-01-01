package ui

import (
	"fmt"
	"image"
	"io"
	"os/exec"
	"sync"
	"time"

	"fluidsnip/internal/record"
)

// frameAt is one decoded preview frame with its source timestamp.
type frameAt struct {
	img *image.RGBA
	t   float64
}

// ringCap bounds how many decoded frames may sit ahead of the playhead.
const ringCap = 8

// seqDecoder streams RGBA frames out of ffmpeg for the frame-by-frame
// editor. A goroutine decodes sequentially from a start offset into a
// small ring; the UI pops frames by timestamp so playback paces itself.
type seqDecoder struct {
	cmd  *exec.Cmd
	pipe io.ReadCloser
	errs *syncBuffer
	w, h int
	buf  []byte
	t    float64 // timestamp of the next frame the pump will produce
	fps  float64

	mu   sync.Mutex
	ring []frameAt
	slot chan struct{}

	done     chan struct{}
	closed   sync.Once
	waitOnce sync.Once
	pumpErr  error // set when the decode stream fails early
}

// syncBuffer is a small stderr sink that keeps the tail of ffmpeg output.
type syncBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > 4096 {
		b.buf = b.buf[len(b.buf)-4096:]
	}
	return len(p), nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// newDecoder starts decoding `res` from the given offset (seconds). The
// first produced frame is the first source frame at or after `from`.
func newDecoder(ff string, res *record.Result, from float64) (*seqDecoder, error) {
	if ff == "" || res == nil || res.Width == 0 {
		return nil, fmt.Errorf("无法启动解码")
	}
	w, h := previewDims(res.Width, res.Height)
	args := []string{"-ss", fmt3(from), "-i", res.Path,
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"-vf", fmt.Sprintf("scale=%d:%d", w, h),
		"pipe:1"}
	cmd := exec.Command(ff, args...)
	hideExecWindow(cmd)
	var errBuf syncBuffer
	cmd.Stderr = &errBuf
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	d := &seqDecoder{
		cmd:  cmd,
		pipe: pipe,
		errs: &errBuf,
		w:    w,
		h:    h,
		buf:  make([]byte, w*h*4),
		t:    from,
		fps:  fpsOf(res),
		slot: make(chan struct{}, ringCap),
		done: make(chan struct{}),
	}
	go d.pump()
	return d, nil
}

// pump decodes frames one by one until the stream ends or the decoder is
// closed by a seek/stop. The slot channel applies back-pressure so the ring
// never grows past ringCap frames.
func (d *seqDecoder) pump() {
	defer d.wait()
	step := 1 / d.fps
	for {
		select {
		case <-d.done:
			return
		default:
		}
		if _, err := io.ReadFull(d.pipe, d.buf); err != nil {
			d.mu.Lock()
			d.pumpErr = err
			d.mu.Unlock()
			return
		}
		img := &image.RGBA{
			Pix:    append([]byte(nil), d.buf...),
			Stride: d.w * 4,
			Rect:   image.Rect(0, 0, d.w, d.h),
		}
		select {
		case d.slot <- struct{}{}:
		case <-d.done:
			return
		}
		d.mu.Lock()
		d.ring = append(d.ring, frameAt{img: img, t: d.t})
		d.mu.Unlock()
		d.t += step
	}
}

// popBefore removes every frame whose timestamp is ≤ t and returns the
// newest of them — the frame the playhead should currently show.
func (d *seqDecoder) popBefore(t float64) (frameAt, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.ring) == 0 || d.ring[0].t > t {
		return frameAt{}, false
	}
	f := d.ring[0]
	d.ring = d.ring[1:]
	<-d.slot
	for len(d.ring) > 0 && d.ring[0].t <= t {
		f = d.ring[0]
		d.ring = d.ring[1:]
		<-d.slot
	}
	return f, true
}

// popAny removes the oldest queued frame regardless of timestamp — the
// exact next frame for single-frame stepping.
func (d *seqDecoder) popAny() (frameAt, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.ring) == 0 {
		return frameAt{}, false
	}
	f := d.ring[0]
	d.ring = d.ring[1:]
	<-d.slot
	return f, true
}

// wait reaps the ffmpeg process once, releasing the handles that would
// otherwise keep the source video locked.
func (d *seqDecoder) wait() {
	d.waitOnce.Do(func() { d.cmd.Wait() })
}

// close kills the ffmpeg process and waits for it to exit; safe to call more
// than once.
func (d *seqDecoder) close() {
	d.closed.Do(func() { close(d.done) })
	if d.cmd.Process != nil {
		d.cmd.Process.Kill()
	}
	d.pipe.Close()
	d.wait()
}

// waitFrame blocks briefly for the next frame, used by the asynchronous
// first-frame pull after a seek.
func (d *seqDecoder) waitFrame() (frameAt, bool) {
	for i := 0; i < 50; i++ {
		if f, ok := d.popAny(); ok {
			return f, true
		}
		select {
		case <-d.done:
			return frameAt{}, false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return frameAt{}, false
}

// previewDims scales a video size down for the preview, keeping even
// dimensions as required by most encoders.
func previewDims(w, h int) (int, int) {
	const maxW = 640
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	return w - w%2, h - h%2
}

// fpsOf estimates the source frame rate from the recording result.
func fpsOf(res *record.Result) float64 {
	if res != nil && res.Count > 0 && res.Duration > 0 {
		if f := float64(res.Count) / res.Duration; f >= 1 && f <= 60 {
			return f
		}
	}
	return 10
}

// frameStep is the duration of one source frame.
func (s *videoPostUI) frameStep() float64 { return 1 / s.sourceFPS() }

// sourceFPS estimates the source frame rate from the recording result.
func (s *videoPostUI) sourceFPS() float64 { return fpsOf(s.res) }

// inMemoryFrames reports whether the recording carries its frames in RAM
// (GIF fallback path); stepping then needs no ffmpeg at all.
func (s *videoPostUI) inMemoryFrames() bool {
	return s.res != nil && len(s.res.Frames) > 0
}

// frameFromMemory extracts the frame closest to t from the in-memory
// recording.
func (s *videoPostUI) frameFromMemory(t float64) *image.RGBA {
	return record.ExtractFrameAt(s.res.Frames, t)
}
