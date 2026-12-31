package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"fluidsnip/internal/record"
)

// TestSeqDecoder exercises the ffmpeg pipe decoder end to end with a
// generated test clip. It is skipped when no sidecar ffmpeg is available.
func TestSeqDecoder(t *testing.T) {
	ff := filepath.Join("..", "..", "bin", "ffmpeg.exe")
	if _, err := os.Stat(ff); err != nil {
		t.Skip("no sidecar ffmpeg")
	}
	out := filepath.Join(t.TempDir(), "clip.mp4")
	cmd := exec.Command(ff, "-y", "-f", "lavfi", "-i", "testsrc=duration=1:size=320x180:rate=10",
		"-pix_fmt", "yuv420p", out)
	if err := cmd.Run(); err != nil {
		t.Fatalf("generate clip: %v", err)
	}
	res := &record.Result{Path: out, Format: "mp4", Width: 320, Height: 180, Count: 10, Duration: 1}

	d, err := newDecoder(ff, res, 0)
	if err != nil {
		t.Fatalf("newDecoder: %v", err)
	}
	defer d.close()

	seen := 0
	for i := 0; i < 40; i++ {
		if f, ok := d.popAny(); ok {
			if f.img == nil || f.img.Bounds().Dx() != 320 {
				t.Fatalf("frame %d: bad image %v", seen, f.img)
			}
			if seen > 0 && f.t <= 0 {
				t.Fatalf("frame %d: timestamp %v not advancing", seen, f.t)
			}
			seen++
			continue
		}
		if seen >= 5 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if seen < 5 {
		d.mu.Lock()
		perr := d.pumpErr
		d.mu.Unlock()
		t.Fatalf("decoded only %d frames, pumpErr=%v stderr=%s", seen, perr, d.errs)
	}
}

func TestPopBeforePacing(t *testing.T) {
	// Frames queued beyond t must stay in the ring for later ticks.
	d := &seqDecoder{slot: make(chan struct{}, 8)}
	for i := 0; i < 3; i++ {
		d.slot <- struct{}{}
		d.ring = append(d.ring, frameAt{t: float64(i) * 0.1})
	}
	f, ok := d.popBefore(0.15) // playhead at 0.15s: frames 0.0/0.1 due, 0.2 not
	if !ok || f.t != 0.1 {
		t.Fatalf("popBefore got %v ok=%v", f, ok)
	}
	if len(d.ring) != 1 || d.ring[0].t != 0.2 {
		t.Fatalf("ring kept %v", d.ring)
	}
}
