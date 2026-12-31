//go:build windows

package cliphist

import (
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"fluidsnip/internal/clipboard"
)

const (
	wmClipboardUpdate = 0x031D
	wmQuit            = 0x0012
	gwlpWndProc       = ^uintptr(3) // GWLP_WNDPROC == -4
)

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	procAddClipListen = user32.NewProc("AddClipboardFormatListener")
	procRemoveListen  = user32.NewProc("RemoveClipboardFormatListener")
	procCreateWindow  = user32.NewProc("CreateWindowExW")
	procSetWindowLong = user32.NewProc("SetWindowLongPtrW")
	procGetWindowLong = user32.NewProc("GetWindowLongPtrW")
	procCallWindow    = user32.NewProc("CallWindowProcW")
	procGetMessage    = user32.NewProc("GetMessageW")
	procDispatchMsg   = user32.NewProc("DispatchMessageW")
	procPostMessage   = user32.NewProc("PostMessageW")
	procDestroyWindow = user32.NewProc("DestroyWindow")
	procOpenClipWnd   = user32.NewProc("GetOpenClipboardWindow")
	procGetSeqNum     = user32.NewProc("GetClipboardSequenceNumber")
)

type msg struct {
	Window  uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

// Listener watches system clipboard updates and feeds the store.
type Listener struct {
	store     *Store
	reader    clipboard.Reader
	hwnd      uintptr
	defProc   uintptr // original STATIC wndproc, for message forwarding
	wndProcCb uintptr // syscall.NewCallback handle for our wndproc
	// lastSeq tracks GetClipboardSequenceNumber for the polling fallback:
	// on this machine rapid successive clipboard writes can be delayed or
	// dropped by an external clipboard-active program before they ever
	// reach our window, so the sequence number is the reliable change
	// signal. Polling costs one syscall per 2s — no measurable overhead.
	lastSeq atomic.Uint32
}

// StartListener begins watching clipboard updates on a dedicated OS thread.
// The returned error reports setup failures; a nil error means updates are
// already being delivered to the store.
func StartListener(store *Store, reader clipboard.Reader) (*Listener, error) {
	l := &Listener{store: store, reader: reader}
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		l.run(started)
	}()
	return l, <-started
}

// run creates the listener window and pumps messages until Stop. It sends
// the setup result on started: nil once listening has actually started, or
// the failure reason.
//
// The window is an instance of the pre-registered STATIC class, subclassed
// with our own wndproc. RegisterClassExW/W proved unreliable here (returns
// 0 without a last error on this machine), while window creation from a
// system class works fine — so we register nothing and subclass instead.
// A top-level (not HWND_MESSAGE) window is required: WM_CLIPBOARDUPDATE is
// delivered like a broadcast, and message-only windows never receive it.
func (l *Listener) run(started chan<- error) {
	staticCls, _ := syscall.UTF16PtrFromString("STATIC")
	name, _ := syscall.UTF16PtrFromString("sfjnip clipboard listener")

	hwnd, lastErr, _ := procCreateWindow.Call(
		0,
		uintptr(unsafe.Pointer(staticCls)),
		uintptr(unsafe.Pointer(name)),
		0, 0, 0, 0, 0,
		0 /* parent: desktop */, 0, 0, 0)
	if hwnd == 0 {
		clipDebugLog("setup: CreateWindowExW failed errno=%d", lastErr)
		started <- fmt.Errorf("CreateWindowExW failed (errno=%d)", lastErr)
		return
	}
	l.hwnd = hwnd

	l.wndProcCb = syscall.NewCallback(l.wndProc)
	prev, lastErr, _ := procSetWindowLong.Call(hwnd, gwlpWndProc, l.wndProcCb)
	if prev == 0 && lastErr != 0 {
		clipDebugLog("setup: SetWindowLongPtrW failed errno=%d", lastErr)
		procDestroyWindow.Call(hwnd)
		l.hwnd = 0
		started <- fmt.Errorf("SetWindowLongPtrW failed (errno=%d)", lastErr)
		return
	}
	l.defProc = prev

	if ret, lastErr, _ := procAddClipListen.Call(hwnd); ret == 0 {
		clipDebugLog("setup: AddClipboardFormatListener failed errno=%d", lastErr)
		procDestroyWindow.Call(hwnd)
		l.hwnd = 0
		started <- fmt.Errorf("AddClipboardFormatListener failed (errno=%d)", lastErr)
		return
	}
	started <- nil
	clipDebugLog("listening: hwnd=%#x", hwnd)

	if s, _, _ := procGetSeqNum.Call(); s != 0 {
		l.lastSeq.Store(uint32(s))
	}
	go l.poller()

	var m msg
	for {
		ret, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if ret == 0 || ^uintptr(0) == ret { // WM_QUIT or error
			break
		}
		procDispatchMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
	procRemoveListen.Call(hwnd)
	procDestroyWindow.Call(hwnd)
	l.hwnd = 0 // tells the poller goroutine to exit
}

// poller is the safety net for dropped/delayed WM_CLIPBOARDUPDATE
// notifications: every two seconds it compares the clipboard sequence
// number and grabs when it changed without a matching update. Content
// identical to the newest entry is absorbed by Store dedup, so a poll that
// races an already-delivered update never creates a duplicate.
func (l *Listener) poller() {
	for {
		time.Sleep(2 * time.Second)
		if l.hwnd == 0 {
			return
		}
		seq, _, _ := procGetSeqNum.Call()
		if seq == 0 || uint32(seq) == l.lastSeq.Load() {
			continue
		}
		clipDebugLog("poller: seq %d -> %d", l.lastSeq.Load(), seq)
		l.grab()
	}
}

// Stop signals the listener thread to exit.
func (l *Listener) Stop() {
	if l.hwnd != 0 {
		procPostMessage.Call(l.hwnd, wmQuit, 0, 0)
	}
}

// wndProc intercepts WM_CLIPBOARDUPDATE and forwards everything else to the
// original STATIC window procedure.
func (l *Listener) wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	if message == wmClipboardUpdate {
		clipDebugLog("wndProc: clipboard update received")
		l.grab()
		return 0
	}
	ret, _, _ := procCallWindow.Call(l.defProc, hwnd, message, wParam, lParam)
	return ret
}

// grab snapshots the current clipboard into the store. Runs on the listener
// thread; clipboard reads there are natural since we are the notified window.
//
// The update notification often arrives while the writing application still
// holds the clipboard open (frequently ourselves, e.g. copy-from-history),
// which makes reads fail. While GetOpenClipboardWindow reports a holder,
// retry briefly before giving up.
func (l *Listener) grab() {
	for attempt := 0; ; attempt++ {
		if l.capture() {
			if s, _, _ := procGetSeqNum.Call(); s != 0 {
				l.lastSeq.Store(uint32(s))
			}
			clipDebugLog("grab: done (attempt %d)", attempt+1)
			return
		}
		holder, _, _ := procOpenClipWnd.Call()
		if holder == 0 || attempt >= 10 {
			clipDebugLog("grab: gave up after %d attempts", attempt+1)
			return
		}
		time.Sleep(60 * time.Millisecond)
	}
}

// capture performs one read attempt and stores the result.
func (l *Listener) capture() bool {
	now := time.Now()
	if text, ok := l.reader.ReadText(); ok && text != "" {
		clipDebugLog("grab text: %d bytes", len(text))
		l.store.Add(Entry{Time: now, Kind: Text, Text: text})
		return true
	}
	if img, ok := l.reader.ReadImage(); ok {
		clipDebugLog("grab image: %dx%d", img.Bounds().Dx(), img.Bounds().Dy())
		// Compress immediately and drop the raw frame: the clipboard
		// update is a background event, so the ~100ms encode happens
		// off the UI thread and the 14MB RGBA never lingers in memory.
		if e, ok := MakeImageEntry(now, img); ok {
			clipDebugLog("grab image: png %d bytes", len(e.PNG))
			l.store.Add(e)
			return true
		}
		return false
	}
	clipDebugLog("grab: nothing readable")
	return false
}

// clipDebugLog appends to the SFJNIP_CLIP_DEBUG file when set; TEMPORARY
// diagnostics for the clipboard listener chain.
func clipDebugLog(format string, args ...any) {
	path := os.Getenv("SFJNIP_CLIP_DEBUG")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, time.Now().Format("15:04:05.000")+" "+format+"\n", args...)
}
