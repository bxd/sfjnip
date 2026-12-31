package record

import (
	"os"
	"testing"
	"time"
)

// TestAudioDumpPCM captures ~2s of loopback audio to /tmp/audiodump.raw for
// offline analysis, and prints the mix format's SubFormat GUID.
func TestAudioDumpPCM(t *testing.T) {
	a, err := newSystemAudio()
	if err != nil {
		t.Fatalf("newSystemAudio: %v", err)
	}
	defer a.stop()
	t.Logf("mix: tag=%d ch=%d rate=%d bits=%d align=%d", a.mix.FormatTag, a.mix.Channels, a.mix.SamplesPerSec, a.mix.BitsPerSample, a.mix.BlockAlign)

	pipe := audioPipeName()
	if err := a.makePipe(pipe); err != nil {
		t.Fatalf("makePipe: %v", err)
	}
	// Drain the pipe into a file while capture runs.
	done := make(chan struct{})
	if err := a.startCapture(done); err != nil {
		t.Fatalf("startCapture: %v", err)
	}
	f, err := os.Create(`C:/Users/Allen.YC/AppData/Local/Temp/audiodump.raw`)
	if err != nil {
		t.Fatalf("create dump: %v", err)
	}
	// Reader: open the pipe client end and copy. Simpler: read from the same
	// name via os.OpenFile (client side of the named pipe).
	cl, err := os.OpenFile(pipe, os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("open pipe client: %v", err)
	}
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := cl.Read(buf)
			if n > 0 {
				f.Write(buf[:n])
			}
			if err != nil {
				break
			}
			select {
			case <-done:
				cl.Close()
				return
			default:
			}
		}
	}()
	time.Sleep(2 * time.Second)
	close(done)
	a.stop()
	cl.Close()
	f.Close()
	st, _ := os.Stat(`C:/Users/Allen.YC/AppData/Local/Temp/audiodump.raw`)
	t.Logf("dumped %d bytes", st.Size())
}
