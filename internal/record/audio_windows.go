package record

import (
	"fmt"
	"log"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

// systemAudio captures the system's audio output via WASAPI loopback and
// feeds PCM into ffmpeg through a Win32 named pipe. All COM work runs on
// one goroutine; failures degrade to a silent recording, never abort one.
type systemAudio struct {
	pipeName string
	pipe     *os.File // named-pipe server write end

	client   *ole.IUnknown // IAudioClient
	capture  *ole.IUnknown // IAudioCaptureClient
	mix      waveFormatEx
	f32      bool // mix format is IEEE float (f32le), else s16le
	stopped  sync.Once
	stopWait sync.WaitGroup

	// diagnostics, filled by pump and logged in stop
	pkts, discPkts, silentPkts, overrunPkts int64
}

// GUIDs for the WASAPI COM interfaces.
var (
	clsidMMDeviceEnumerator = ole.NewGUID("{BCDE0395-E52F-467C-8E3D-C4579291692E}")
	iidIMMDeviceEnumerator  = ole.NewGUID("{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	iidIAudioClient         = ole.NewGUID("{1CB9AD4C-DBFA-4C32-B178-C2F568A703B2}")
	iidIAudioCaptureClient  = ole.NewGUID("{C8ADBD64-E71E-48A0-A4DE-185C395CD317}")
)

// waveFormatEx mirrors the Win32 structure.
type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	CbSize         uint16
}

// vtables follow IUnknown (3 methods) plus the interface's own, in order.
type immDeviceEnumeratorVtbl struct {
	QueryInterface, AddRef, Release        uintptr
	EnumAudioEndpoints                     uintptr
	GetDefaultAudioEndpoint                uintptr
	GetDevice                              uintptr
	RegisterEndpointNotificationCallback   uintptr
	UnregisterEndpointNotificationCallback uintptr
}

// IMMDevice's methods start with Activate (winapi IMMDeviceVtbl order).
type immDeviceVtbl struct {
	QueryInterface, AddRef, Release uintptr
	Activate                        uintptr
	OpenPropertyStore               uintptr
	GetId, GetState                 uintptr
}

type audioClientVtbl struct {
	QueryInterface, AddRef, Release uintptr
	Initialize                      uintptr
	GetBufferSize                   uintptr
	GetStreamLatency                uintptr
	GetCurrentPadding               uintptr
	IsFormatSupported               uintptr
	GetMixFormat                    uintptr
	GetDevicePeriod                 uintptr
	Start, Stop, Reset              uintptr
	SetEventHandle                  uintptr
	GetService                      uintptr
	GetFrequency                    uintptr
}

type captureClientVtbl struct {
	QueryInterface, AddRef, Release uintptr
	GetBuffer, ReleaseBuffer        uintptr
	GetNextPacketSize               uintptr
}

// newSystemAudio initialises COM and the loopback capture client. The mix
// format is read here so ffmpeg arguments can be built before start().
func newSystemAudio() (*systemAudio, error) {
	_ = ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED) // S_FALSE / changed mode are fine

	enum, err := ole.CreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
	if err != nil {
		return nil, fmt.Errorf("MMDeviceEnumerator: %w", err)
	}
	defer enum.Release()

	dev := &ole.IUnknown{}
	vtE := (*immDeviceEnumeratorVtbl)(unsafe.Pointer(enum.RawVTable))
	if hr, _, _ := syscall.SyscallN(vtE.GetDefaultAudioEndpoint,
		uintptr(unsafe.Pointer(enum)), 0 /*eRender*/, 0 /*eConsole*/, uintptr(unsafe.Pointer(&dev))); hr != 0 || dev == nil {
		return nil, fmt.Errorf("GetDefaultAudioEndpoint: hr=0x%x", hr)
	}
	defer dev.Release()

	ac := &ole.IUnknown{}
	vtD := (*immDeviceVtbl)(unsafe.Pointer(dev.RawVTable))
	if hr, _, _ := syscall.SyscallN(vtD.Activate,
		uintptr(unsafe.Pointer(dev)),
		uintptr(unsafe.Pointer(iidIAudioClient)),
		1 /*CLSCTX_ALL*/, 0, uintptr(unsafe.Pointer(&ac))); hr != 0 || ac == nil {
		return nil, fmt.Errorf("Activate IAudioClient: hr=0x%x", hr)
	}

	sa := &systemAudio{client: ac}
	vtA := (*audioClientVtbl)(unsafe.Pointer(ac.RawVTable))
	var wfPtr uintptr
	if hr, _, _ := syscall.SyscallN(vtA.GetMixFormat,
		uintptr(unsafe.Pointer(ac)), uintptr(unsafe.Pointer(&wfPtr))); hr != 0 || wfPtr == 0 {
		ac.Release()
		return nil, fmt.Errorf("GetMixFormat: hr=0x%x", hr)
	}
	sa.mix = *(*waveFormatEx)(unsafe.Pointer(wfPtr))
	sa.f32 = sa.mix.FormatTag == 3 // WAVE_FORMAT_IEEE_FLOAT
	if sa.mix.FormatTag == 65534 { // WAVE_FORMAT_EXTENSIBLE: read SubFormat GUID
		// Layout: WAVEFORMATEX(18) + Samples union WORD(2) + ChannelMask(4) → SubFormat at 24.
		sub := (*ole.GUID)(unsafe.Add(unsafe.Pointer(wfPtr), 24))
		sa.f32 = sub.Data1 == 3 // KSDATAFORMAT_SUBTYPE_IEEE_FLOAT
	}
	if !sa.f32 && sa.mix.BitsPerSample == 32 && sa.mix.FormatTag == 65534 {
		// The shared-mode engine mix format is IEEE float at 32 bits; fall back
		// to that if the SubFormat GUID was unreadable (wrong header size).
		sa.f32 = true
	}

	// wfPtr must stay alive through Initialize — it is the format argument.
	if hr, _, _ := syscall.SyscallN(vtA.Initialize,
		uintptr(unsafe.Pointer(ac)),
		0,          // AUDCLNT_SHAREMODE_SHARED
		0x00020000, // AUDCLNT_STREAMFLAGS_LOOPBACK
		2_000_000,  // 200 ms capture buffer headroom
		0,          // periodicity: shared mode requires 0
		wfPtr,      // mix format
		0,          // nil session GUID
	); hr != 0 {
		ole.CoTaskMemFree(wfPtr)
		ac.Release()
		return nil, fmt.Errorf("Initialize loopback: hr=0x%x", hr)
	}
	ole.CoTaskMemFree(wfPtr)

	capc := &ole.IUnknown{}
	if hr, _, _ := syscall.SyscallN(vtA.GetService,
		uintptr(unsafe.Pointer(ac)),
		uintptr(unsafe.Pointer(iidIAudioCaptureClient)),
		uintptr(unsafe.Pointer(&capc))); hr != 0 || capc == nil {
		ac.Release()
		return nil, fmt.Errorf("GetService capture: hr=0x%x", hr)
	}
	sa.capture = capc
	return sa, nil
}

// makePipe creates the named-pipe server the ffmpeg command will open as
// its audio input. Call it BEFORE starting ffmpeg so the input is openable.
func (sa *systemAudio) makePipe(pipeName string) error {
	sa.pipeName = pipeName
	h, err := windows.CreateNamedPipe(windows.StringToUTF16Ptr(pipeName),
		windows.PIPE_ACCESS_OUTBOUND|0x00080000, // FILE_FLAG_FIRST_PIPE_INSTANCE
		windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		// 4 MB out buffer: ffmpeg interleaves huge video frames (29.5 MB each
		// at 5K) with audio reads, so the audio side must absorb several
		// seconds of PCM or the capture buffer overruns and crackles.
		1, 4<<20, 1<<16, 0, nil)
	if err != nil {
		return fmt.Errorf("CreateNamedPipe: %w", err)
	}
	sa.pipe = os.NewFile(uintptr(h), pipeName)
	return nil
}

// startCapture accepts the ffmpeg client, starts WASAPI capture and pumps
// PCM until done or the reader goes away.
func (sa *systemAudio) startCapture(done <-chan struct{}) error {
	h := windows.Handle(sa.pipe.Fd())

	connected := make(chan error, 1)
	// The pipe is synchronous; ConnectNamedPipe(nil) blocks this helper
	// goroutine until ffmpeg opens its end (or returns immediately with
	// ERROR_PIPE_CONNECTED if it already did).
	go func() {
		err := windows.ConnectNamedPipe(h, nil)
		switch {
		case err == nil, err == windows.ERROR_PIPE_CONNECTED:
			connected <- nil
		default:
			connected <- err
		}
	}()

	vtA := (*audioClientVtbl)(unsafe.Pointer(sa.client.RawVTable))
	if hr, _, _ := syscall.SyscallN(vtA.Start, uintptr(unsafe.Pointer(sa.client))); hr != 0 {
		return fmt.Errorf("audio Start: hr=0x%x", hr)
	}

	sa.stopWait.Add(1)
	go sa.pump(done, connected)
	return nil
}

// pump writes captured PCM to the pipe until done or the reader goes away.
func (sa *systemAudio) pump(done <-chan struct{}, connected <-chan error) {
	defer sa.stopWait.Done()
	if err := <-connected; err != nil {
		return
	}
	vtC := (*captureClientVtbl)(unsafe.Pointer(sa.capture.RawVTable))
	obj := uintptr(unsafe.Pointer(sa.capture))
	for {
		select {
		case <-done:
			return
		default:
		}
		var pkt uint32
		if hr, _, _ := syscall.SyscallN(vtC.GetNextPacketSize, obj, uintptr(unsafe.Pointer(&pkt))); hr != 0 {
			return
		}
		if pkt == 0 {
			time.Sleep(8 * time.Millisecond)
			continue
		}
		var data uintptr
		var frames, flags uint32
		var devPos, qpcPos uint64
		if hr, _, _ := syscall.SyscallN(vtC.GetBuffer,
			obj,
			uintptr(unsafe.Pointer(&data)),
			uintptr(unsafe.Pointer(&frames)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&devPos)),
			uintptr(unsafe.Pointer(&qpcPos)),
		); hr != 0 {
			return
		}
		sa.pkts++
		if flags&0x1 != 0 { // AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY
			sa.discPkts++
		}
		if flags&0x2 != 0 { // SILENT
			sa.silentPkts++
		}
		if flags&0x4 != 0 { // TIMESTAMP_ERROR
			sa.overrunPkts++
		}
		size := int(frames) * int(sa.mix.BlockAlign)
		if size > 0 {
			var raw []byte
			if flags&0x2 != 0 { // AUDCLNT_BUFFERFLAGS_SILENT
				raw = make([]byte, size)
			} else {
				raw = unsafe.Slice((*byte)(unsafe.Pointer(data)), size)
			}
			if dbg := os.Getenv("SFJNIP_AUDIO_DEBUG"); dbg != "" {
				if df, err := os.OpenFile(dbg, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
					df.Write(raw)
					df.Close()
				}
			}
			if _, err := sa.pipe.Write(raw); err != nil {
				syscall.SyscallN(vtC.ReleaseBuffer, obj, uintptr(frames))
				return
			}
		}
		syscall.SyscallN(vtC.ReleaseBuffer, obj, uintptr(frames))
	}
}

// stop ends capture and releases everything. Safe to call more than once.
func (sa *systemAudio) stop() {
	sa.stopped.Do(func() {
		if sa.client != nil {
			vtA := (*audioClientVtbl)(unsafe.Pointer(sa.client.RawVTable))
			syscall.SyscallN(vtA.Stop, uintptr(unsafe.Pointer(sa.client)))
		}
		if sa.pipe != nil {
			sa.pipe.Close()
			sa.pipe = nil
		}
	})
	sa.stopWait.Wait()
	log.Printf("sfjnip: 音频采集统计 pkts=%d disc=%d silent=%d tsErr=%d",
		sa.pkts, sa.discPkts, sa.silentPkts, sa.overrunPkts)
	if sa.capture != nil {
		sa.capture.Release()
		sa.capture = nil
	}
	if sa.client != nil {
		sa.client.Release()
		sa.client = nil
	}
	// Note: no CoUninitialize — recordings may repeat on different goroutines
	// and an unbalanced release would break later COM users in-process.
}

// inputArgs are the ffmpeg arguments that read this capture as an input.
func (sa *systemAudio) inputArgs(pipeName string) []string {
	format := "s16le"
	if sa.f32 {
		format = "f32le"
	}
	return []string{
		"-f", format,
		"-ar", fmt.Sprint(sa.mix.SamplesPerSec),
		"-ac", fmt.Sprint(sa.mix.Channels),
		"-i", pipeName,
	}
}

// audioPipeName builds a unique Win32 named-pipe path.
func audioPipeName() string {
	return fmt.Sprintf(`\\.\pipe\sfjnip-audio-%d-%d`, os.Getpid(), time.Now().UnixNano())
}
