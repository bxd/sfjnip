package hotkey

import (
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"fluidsnip/internal/actions"
)

// hotkeyDebug appends to the SFJNIP_HOTKEY_DEBUG file when set; TEMPORARY
// diagnostics for the global-hotkey chain. The hook callback runs for every
// keystroke system-wide, so logging stays env-gated and out of production.
func hotkeyDebug(format string, args ...any) {
	path := os.Getenv("SFJNIP_HOTKEY_DEBUG")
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

const (
	whKeyboardLL = 13
	hcAction     = 0
	llkHFUp      = 0x00000080
	wmQuit       = 0x0012
)

var (
	user32                = windows.NewLazySystemDLL("user32.dll")
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procSetWindowsHookEx  = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHook = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx    = user32.NewProc("CallNextHookEx")
	procGetMessage        = user32.NewProc("GetMessageW")
	procPostThreadMessage = user32.NewProc("PostThreadMessageW")
	procGetModuleHandle   = kernel32.NewProc("GetModuleHandleW")
	procGetAsyncKeyState  = user32.NewProc("GetAsyncKeyState")
)

type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

// sessionBindings is the current set of temporary single-combo shortcuts
// active only while installed (e.g. recording start/stop and cancel).
type sessionBindings struct {
	list []sessionBinding
}

type sessionBinding struct {
	key  string
	mods Modifiers
	fn   func()
}

// modVKs maps the virtual-key codes of the four modifiers to their bit, for
// the GetAsyncKeyState resync in proc.
var modVKs = map[uint32]Modifiers{
	0x10: ModShift,
	0x11: ModCtrl,
	0x12: ModAlt,
	0x5B: ModWin, // VK_LWIN
	0x5C: ModWin, // VK_RWIN
}

// platformHook installs a WH_KEYBOARD_LL hook on a dedicated OS thread with a
// message loop, as required by Windows for low-level global hooks.
type platformHook struct {
	matcher    atomic.Pointer[Matcher]
	session    atomic.Pointer[sessionBindings]
	events     chan<- actions.ID
	hookHandle uintptr
	threadID   uint32
	held       Modifiers
	// downVK marks virtual keys currently seen as pressed. Windows re-sends
	// key-down while a key is held; those auto-repeats must not advance or
	// reset sequence state, and are filtered here.
	downVK [256]bool
	done   chan struct{}
}

func newHook(m *Matcher, out chan<- actions.ID) (*platformHook, error) {
	h := &platformHook{events: out, done: make(chan struct{})}
	h.matcher.Store(m)
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		h.threadID = windows.GetCurrentThreadId()
		callback := windows.NewCallback(h.proc)
		mod, _, _ := procGetModuleHandle.Call(0)
		handle, _, err := procSetWindowsHookEx.Call(whKeyboardLL, callback, mod, 0)
		if handle == 0 {
			ready <- fmt.Errorf("安装全局键盘钩子失败: %w", err)
			return
		}
		h.hookHandle = handle
		ready <- nil

		var m winMsg
		for {
			ret, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if ret <= 0 {
				break
			}
		}
		procUnhookWindowsHook.Call(handle)
		close(h.done)
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return h, nil
}

// proc is the LowLevelKeyboardProc callback, always called on the hook thread.
func (h *platformHook) proc(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode != hcAction || lParam == 0 {
		return h.callNext(nCode, wParam, lParam)
	}
	info := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
	down := info.Flags&llkHFUp == 0
	if info.VkCode < uint32(len(h.downVK)) {
		if down {
			if h.downVK[info.VkCode] {
				// Auto-repeat of a key that is already held: not a new press.
				return h.callNext(nCode, wParam, lParam)
			}
			h.downVK[info.VkCode] = true
		} else {
			h.downVK[info.VkCode] = false
		}
	}
	key, bit := vkToKey(info.VkCode)
	if bit != 0 {
		if down {
			h.held |= bit
		} else {
			h.held &^= bit
		}
	} else if down {
		// Self-healing: a missed modifier key-up (Windows silently skips LL
		// hook callbacks that time out) would leave a bit stuck in held
		// forever, rejecting every binding — "all hotkeys dead". Re-derive
		// the modifier state from the OS on every non-modifier press so a
		// lost event cannot poison matching. High bit of the return value is
		// "currently pressed".
		held := Modifiers(0)
		for vk, m := range modVKs {
			if ret, _, _ := procGetAsyncKeyState.Call(uintptr(vk)); ret&0x8000 != 0 {
				held |= m
			}
		}
		if held != h.held {
			hotkeyDebug("proc: held resync %#x -> %#x", h.held, held)
			h.held = held
		}
	}
	hotkeyDebug("proc: key=%q held=%d down=%v vk=%#x", key, h.held, down, info.VkCode)
	if key == "" {
		return h.callNext(nCode, wParam, lParam)
	}
	// Session bindings (recording start/stop and cancel) outrank the global
	// matcher and swallow the key so the focused app does not also act on it.
	// Matching requires the held modifiers to be exactly the binding's,
	// mirroring local-shortcut semantics.
	if set := h.session.Load(); set != nil && down {
		for _, sb := range set.list {
			if key == sb.key && h.held == sb.mods {
				go sb.fn()
				return 1
			}
		}
	}
	action, suppress := h.matcher.Load().Process(Event{Key: key, Mods: h.held, Down: down}, nowTime())
	if action != "" || suppress {
		hotkeyDebug("proc: matched action=%s suppress=%v held=%d", action, suppress, h.held)
	}
	// Deliver the action before honoring suppression: a completed sequence
	// both suppresses its final key and triggers its action.
	if action != "" {
		select {
		case h.events <- action:
		default:
		}
	}
	if suppress {
		return 1
	}
	return h.callNext(nCode, wParam, lParam)
}

func (h *platformHook) callNext(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	ret, _, _ := procCallNextHookEx.Call(h.hookHandle, uintptr(nCode), wParam, lParam)
	return ret
}

func (h *platformHook) setMatcher(m *Matcher) { h.matcher.Store(m) }

func (h *platformHook) setSession(list []sessionBinding) {
	if len(list) == 0 {
		h.session.Store(nil)
		return
	}
	h.session.Store(&sessionBindings{list: list})
}

func (h *platformHook) Stop() {
	if h.threadID == 0 {
		return
	}
	procPostThreadMessage.Call(uintptr(h.threadID), wmQuit, 0, 0)
	<-h.done
}

// vkToKey maps a virtual-key code to the normalized key name and, for modifier
// keys, its Modifiers bit.
func vkToKey(vk uint32) (string, Modifiers) {
	switch vk {
	case 0x10: // VK_SHIFT
		return "shift", ModShift
	case 0x11: // VK_CONTROL
		return "ctrl", ModCtrl
	case 0x12: // VK_MENU
		return "alt", ModAlt
	case 0x5B, 0x5C: // VK_LWIN, VK_RWIN
		return "win", ModWin
	case 0x08:
		return "backspace", 0
	case 0x09:
		return "tab", 0
	case 0x0D:
		return "enter", 0
	case 0x14:
		return "capslock", 0
	case 0x1B:
		return "escape", 0
	case 0x20:
		return "space", 0
	case 0x21:
		return "pageup", 0
	case 0x22:
		return "pagedown", 0
	case 0x23:
		return "end", 0
	case 0x24:
		return "home", 0
	case 0x25:
		return "left", 0
	case 0x26:
		return "up", 0
	case 0x27:
		return "right", 0
	case 0x28:
		return "down", 0
	case 0x2D:
		return "insert", 0
	case 0x2E:
		return "delete", 0
	case 0x2C:
		return "printscreen", 0
	case 0x90:
		return "numlock", 0
	case 0x91:
		return "scrolllock", 0
	case 0x60, 0x61, 0x62, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69:
		return fmt.Sprintf("numpad%d", vk-0x60), 0
	case 0x6A:
		return "numpad*", 0
	case 0x6B:
		return "numpad+", 0
	case 0x6C:
		return "numpad.", 0
	case 0x6D:
		return "numpad-", 0
	case 0x6E:
		return "numpad.", 0
	case 0x6F:
		return "numpad/", 0
	}
	if vk >= 0x70 && vk <= 0x87 {
		return fmt.Sprintf("f%d", vk-0x6F), 0
	}
	if vk >= 'A' && vk <= 'Z' {
		return string(rune(vk + 32)), 0
	}
	if vk >= '0' && vk <= '9' {
		return string(rune(vk)), 0
	}
	switch vk {
	case 0xBA:
		return ";", 0
	case 0xBB:
		return "=", 0
	case 0xBC:
		return ",", 0
	case 0xBD:
		return "-", 0
	case 0xBE:
		return ".", 0
	case 0xBF:
		return "/", 0
	case 0xC0:
		return "`", 0
	case 0xDB:
		return "[", 0
	case 0xDC:
		return "\\", 0
	case 0xDD:
		return "]", 0
	case 0xDE:
		return "'", 0
	}
	return "", 0
}
