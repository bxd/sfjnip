package record

import "testing"

// TestAudioInitDiag reports why loopback capture fails to come up, if it does.
// It only initialises and stops — nothing is recorded.
func TestAudioInitDiag(t *testing.T) {
	a, err := newSystemAudio()
	if err != nil {
		t.Fatalf("newSystemAudio: %v", err)
	}
	defer a.stop()
	t.Logf("mix: tag=%d ch=%d rate=%d bits=%d align=%d f32=%v",
		a.mix.FormatTag, a.mix.Channels, a.mix.SamplesPerSec, a.mix.BitsPerSample, a.mix.BlockAlign, a.f32)
	pipe := audioPipeName()
	if err := a.makePipe(pipe); err != nil {
		t.Fatalf("makePipe: %v", err)
	}
	done := make(chan struct{})
	if err := a.startCapture(done); err != nil {
		t.Fatalf("startCapture: %v", err)
	}
	t.Log("capture running OK")
	close(done)
	a.stop()
}
