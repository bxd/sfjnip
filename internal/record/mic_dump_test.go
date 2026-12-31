package record

import (
	"os"
	"testing"
	"time"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
)

// TestMicDumpPCM captures ~2s from the default MICROPHONE and dumps it for
// comparison with the render-loopback dump.
func TestMicDumpPCM(t *testing.T) {
	_ = ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)
	enum, err := ole.CreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	defer enum.Release()
	dev := &ole.IUnknown{}
	vtE := (*immDeviceEnumeratorVtbl)(unsafe.Pointer(enum.RawVTable))
	if hr, _, _ := syscall.SyscallN(vtE.GetDefaultAudioEndpoint,
		uintptr(unsafe.Pointer(enum)), 1 /*eCapture*/, 0, uintptr(unsafe.Pointer(&dev))); hr != 0 {
		t.Fatalf("GetDefaultAudioEndpoint(eCapture): hr=0x%x", hr)
	}
	defer dev.Release()

	ac := &ole.IUnknown{}
	vtD := (*immDeviceVtbl)(unsafe.Pointer(dev.RawVTable))
	if hr, _, _ := syscall.SyscallN(vtD.Activate,
		uintptr(unsafe.Pointer(dev)),
		uintptr(unsafe.Pointer(iidIAudioClient)),
		1, 0, uintptr(unsafe.Pointer(&ac))); hr != 0 {
		t.Fatalf("Activate: hr=0x%x", hr)
	}
	vtA := (*audioClientVtbl)(unsafe.Pointer(ac.RawVTable))
	var wfPtr uintptr
	if hr, _, _ := syscall.SyscallN(vtA.GetMixFormat, uintptr(unsafe.Pointer(ac)), uintptr(unsafe.Pointer(&wfPtr))); hr != 0 {
		t.Fatalf("GetMixFormat: hr=0x%x", hr)
	}
	wf := *(*waveFormatEx)(unsafe.Pointer(wfPtr))
	t.Logf("mic mix: tag=%d ch=%d rate=%d bits=%d align=%d", wf.FormatTag, wf.Channels, wf.SamplesPerSec, wf.BitsPerSample, wf.BlockAlign)
	if hr, _, _ := syscall.SyscallN(vtA.Initialize, uintptr(unsafe.Pointer(ac)), 0, 0, 2_000_000, 0, wfPtr, 0); hr != 0 {
		t.Fatalf("Initialize: hr=0x%x", hr)
	}
	capc := &ole.IUnknown{}
	if hr, _, _ := syscall.SyscallN(vtA.GetService, uintptr(unsafe.Pointer(ac)),
		uintptr(unsafe.Pointer(iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capc))); hr != 0 {
		t.Fatalf("GetService: hr=0x%x", hr)
	}
	vtC := (*captureClientVtbl)(unsafe.Pointer(capc.RawVTable))
	obj := uintptr(unsafe.Pointer(capc))
	if hr, _, _ := syscall.SyscallN(vtA.Start, uintptr(unsafe.Pointer(ac))); hr != 0 {
		t.Fatalf("Start: hr=0x%x", hr)
	}

	f, _ := os.Create(`C:/Users/Allen.YC/AppData/Local/Temp/micdump.raw`)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var pkt uint32
		syscall.SyscallN(vtC.GetNextPacketSize, obj, uintptr(unsafe.Pointer(&pkt)))
		if pkt == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		var data uintptr
		var frames, flags uint32
		var dp, qp uint64
		if hr, _, _ := syscall.SyscallN(vtC.GetBuffer, obj, uintptr(unsafe.Pointer(&data)),
			uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&dp)), uintptr(unsafe.Pointer(&qp))); hr != 0 {
			break
		}
		size := int(frames) * int(wf.BlockAlign)
		raw := make([]byte, size)
		if flags&0x2 == 0 && size > 0 {
			copy(raw, unsafe.Slice((*byte)(unsafe.Pointer(data)), size))
		}
		f.Write(raw)
		syscall.SyscallN(vtC.ReleaseBuffer, obj, uintptr(frames))
	}
	syscall.SyscallN(vtA.Stop, uintptr(unsafe.Pointer(ac)))
	f.Close()
	st, _ := os.Stat(`C:/Users/Allen.YC/AppData/Local/Temp/micdump.raw`)
	t.Logf("mic dumped %d bytes", st.Size())
}
