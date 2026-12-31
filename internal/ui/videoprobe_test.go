package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"fluidsnip/internal/ffmpeg"
)

// TestProbeVideoByFFmpeg verifies the local-file metadata path end to end with
// the bundled ffmpeg: it synthesizes a 1s 320x240@10fps mp4, then requires the
// probe (ffprobe when present, else `ffmpeg -i` banner parsing) to report the
// exact geometry, duration and frame rate.
func TestProbeVideoByFFmpeg(t *testing.T) {
	// The test binary runs in internal/ui; the sidecar ffmpeg sits in the
	// repo's bin/ two levels up.
	configured := filepath.Join("..", "..", "bin", "ffmpeg.exe")
	ff := ffmpeg.Resolve(configured)
	if ff == "" {
		t.Skip("bundled ffmpeg not found")
	}
	src := filepath.Join(t.TempDir(), "probe-test.mp4")
	cmd := exec.Command(ff, "-y", "-f", "lavfi", "-i",
		"testsrc=duration=1:size=320x240:rate=10", "-pix_fmt", "yuv420p", src)
	hideExecWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("synthetic clip failed: %v: %s", err, out)
	}
	defer os.Remove(src)

	m, err := probeVideo(configured, src)
	if err != nil {
		t.Fatalf("probeVideo: %v", err)
	}
	if m.Width != 320 || m.Height != 240 {
		t.Errorf("dims %dx%d, want 320x240", m.Width, m.Height)
	}
	if m.Duration < 0.9 || m.Duration > 1.2 {
		t.Errorf("duration %.3f, want ~1.0", m.Duration)
	}
	if m.FPS < 9 || m.FPS > 11 {
		t.Errorf("fps %.2f, want ~10", m.FPS)
	}
	t.Logf("probed: %+v", m)
}
