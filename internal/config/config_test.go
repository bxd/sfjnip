package config

import "testing"

func TestNormalizeClamps(t *testing.T) {
	c := Default()
	c.Record.FPS = 200
	c.Record.MaxSeconds = 1
	c.Clipboard.Max = 0
	c.Normalize()
	if c.Record.FPS < 5 || c.Record.FPS > 30 {
		t.Fatalf("FPS 未被修正: %d", c.Record.FPS)
	}
	if c.Record.MaxSeconds < 5 {
		t.Fatalf("时长未被修正: %d", c.Record.MaxSeconds)
	}
	if c.Clipboard.Max < 5 {
		t.Fatalf("条数未被修正: %d", c.Clipboard.Max)
	}
	if c.Record.Format != "mp4" {
		t.Fatalf("格式默认应为 mp4: %s", c.Record.Format)
	}
}
