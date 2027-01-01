// Package record captures the screen as video.
//
// It depends only on the capture.Capturer interface and, when available, an
// external ffmpeg executable for MP4/GIF encoding. Without ffmpeg it degrades
// to a built-in GIF encoder with reduced quality.
package record

import (
	"fmt"
	"image"
	"sync"
	"time"

	"fluidsnip/internal/capture"
)

// Params describes one recording session.
type Params struct {
	Region     capture.Rect // physical desktop pixels
	FPS        int          // 5..30
	Format     string       // preferred output: "mp4" or "gif"
	FFmpeg     string       // resolved ffmpeg path; "" uses the GIF fallback
	Audio      bool         // capture system audio into MP4 output (WASAPI loopback)
	CacheDir   string       // directory for the in-progress output; "" uses the OS temp directory
}

// Progress is a snapshot of a running session.
type Progress struct {
	Seconds float64
	Frames  int
}

// Frame is one captured frame with its offset from recording start.
type Frame struct {
	Offset time.Duration
	Img    *image.RGBA
}

// Result describes a finished recording. Path is a file in CacheDir (or the
// OS temp directory when CacheDir was empty), ready to be moved or deleted.
type Result struct {
	Path      string
	Format    string
	Width     int
	Height    int
	Count     int
	Duration  float64
	Cancelled bool
	// Temp marks Path as this session's own in-progress recording, safe to
	// delete once the user saves or discards it. Files opened from disk leave
	// it false.
	Temp bool
	// Frames carries the in-memory recording of the GIF fallback path so the
	// post-processing window can trim and re-encode without re-capturing.
	// It is always nil for ffmpeg-produced files.
	Frames []Frame
}

// Session is a running or finished recording.
type Session struct {
	params Params

	cancelCh chan struct{} // closed by Cancel
	finishCh chan struct{} // closed by Stop
	stopOnce sync.Once     // guards finishCh so Stop is idempotent
	capturer capture.Capturer
	done     chan sessionEnd

	mu       sync.Mutex
	progress Progress
	frames   []Frame // fallback path only
}

type sessionEnd struct {
	result *Result
	err    error
}

// Start begins capturing. The session runs without a time limit until Stop
// or Cancel.
func Start(capturer capture.Capturer, p Params) (*Session, error) {
	if p.Region.W <= 0 || p.Region.H <= 0 {
		return nil, fmt.Errorf("录制区域无效")
	}
	if p.FPS < 5 || p.FPS > 30 {
		return nil, fmt.Errorf("帧率超出范围: %d", p.FPS)
	}
	s := &Session{
		params:   p,
		cancelCh: make(chan struct{}),
		finishCh: make(chan struct{}),
		capturer: capturer,
		done:     make(chan sessionEnd, 1),
	}
	go s.run()
	return s, nil
}

// Progress returns the current snapshot.
func (s *Session) Progress() Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

// Stop finalizes the recording and returns the produced file. Closing
// finishCh is what ends the capture loop.
func (s *Session) Stop() (*Result, error) {
	s.stopOnce.Do(func() { close(s.finishCh) })
	end := <-s.done
	return end.result, end.err
}

// Cancel aborts the recording, discarding everything captured so far.
func (s *Session) Cancel() (*Result, error) {
	select {
	case <-s.done:
	default:
		close(s.cancelCh)
	}
	end := <-s.done
	if end.result != nil {
		end.result.Cancelled = true
	}
	return end.result, end.err
}
