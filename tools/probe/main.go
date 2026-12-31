// Command probe is a throwaway diagnostic helper for FluidSnip debugging.
// It can inject keystrokes and mouse drags and report whether an app's
// windows are hung. It is not part of the shipped application.
package main

import (
	"fmt"
	"os"
	"strings"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	procSendInput     = user32.NewProc("SendInput")
	procFindWindowW   = user32.NewProc("FindWindowW")
	procIsHungAppWin  = user32.NewProc("IsHungAppWindow")
	procEnumWindows   = user32.NewProc("EnumWindows")
	procGetWindowTID  = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowText = user32.NewProc("GetWindowTextW")
	procSetCursorPos  = user32.NewProc("SetCursorPos")
	procIsWindowVis   = user32.NewProc("IsWindowVisible")
	procGetWindowRect = user32.NewProc("GetWindowRect")
	procSetForeground = user32.NewProc("SetForegroundWindow")
	procShowWindow    = user32.NewProc("ShowWindow")
	procMoveWindow    = user32.NewProc("MoveWindow")
	procSwitchTo      = user32.NewProc("SwitchToThisWindow")
	procWFP           = user32.NewProc("WindowFromPoint")
	procGetClassName  = user32.NewProc("GetClassNameW")
	kernel32          = windows.NewLazySystemDLL("kernel32.dll")
	procGetPID        = kernel32.NewProc("GetCurrentProcessId")
)

type keybdInput struct {
	kind  uint32
	_     uint32 // union alignment padding
	wVK   uint16
	scan  uint16
	flags uint32
	time  uint32
	extra uintptr
	_     [8]byte // MOUSEINPUT tail padding: sizeof(INPUT) == 40 on x64
}

type mouseInput struct {
	kind  uint32
	_     uint32
	dx    int32
	dy    int32
	flags uint32
	time  uint32
	extra uintptr
	_     [8]byte
}

const (
	inputKeyboard  = 1
	inputMouse     = 0
	keyEventKeyUp  = 0x0002
	mouseLeftDown  = 0x0002
	mouseLeftUp    = 0x0004
	mouseMoveRel   = 0x0001
	mouseMoveAbs   = 0x0002
	swRestore      = 9
)

type rect struct{ L, T, R, B int32 }

func sendMouseMove(dx, dy int32) {
	mi := mouseInput{kind: inputMouse, dx: dx, dy: dy, flags: mouseMoveRel}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&mi)), unsafe.Sizeof(mi))
}

var vkByName = map[string]uint16{
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"enter": 0x0D, "escape": 0x1B, "space": 0x20, "tab": 0x09,
	"ctrl": 0x11, "alt": 0x12, "shift": 0x10,
	"a": 0x41, "b": 0x42, "c": 0x43, "d": 0x44, "e": 0x45, "f": 0x46,
	"g": 0x47, "h": 0x48, "i": 0x49, "j": 0x4A, "k": 0x4B, "l": 0x4C,
	"m": 0x4D, "n": 0x4E, "o": 0x4F, "p": 0x50, "q": 0x51, "r": 0x52,
	"s": 0x53, "t": 0x54, "u": 0x55, "v": 0x56, "w": 0x57, "x": 0x58,
	"y": 0x59, "z": 0x5A, "win": 0x5B,
}

func sendKey(vk uint16) {
	down := keybdInput{kind: inputKeyboard, wVK: vk}
	up := keybdInput{kind: inputKeyboard, wVK: vk, flags: keyEventKeyUp}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&down)), unsafe.Sizeof(down))
	procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
}

func setCursor(x, y int) {
	procSetCursorPos.Call(uintptr(x), uintptr(y))
}

func mouseFlag(flag uint32) {
	mi := mouseInput{kind: inputMouse, flags: flag}
	procSendInput.Call(1, uintptr(unsafe.Pointer(&mi)), unsafe.Sizeof(mi))
}

func sendDrag(x1, y1, x2, y2 int) {
	setCursor(x1, y1)
	time.Sleep(150 * time.Millisecond)
	mouseFlag(mouseLeftDown)
	time.Sleep(120 * time.Millisecond)
	steps := 25
	for i := 1; i <= steps; i++ {
		tx := x1 + (x2-x1)*i/steps
		ty := y1 + (y2-y1)*i/steps
		// Relative moves instead of SetCursorPos: some windows only react
		// to the injected move stream, not to cursor warps.
		cur := getCursor()
		sendMouseMove(int32(tx)-cur.X, int32(ty)-cur.Y)
		time.Sleep(30 * time.Millisecond)
	}
	time.Sleep(120 * time.Millisecond)
	mouseFlag(mouseLeftUp)
}

type point struct{ X, Y int32 }

type pointW struct{ X, Y int32 }

func getCursor() point {
	var p point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	return p
}

func init() {
	// Physical-pixel coordinates: without this, Windows virtualizes cursor
	// coordinates by the DPI factor and drags land elsewhere.
	user32.NewProc("SetProcessDPIAware").Call()
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: probe list <pid> | probe find <title> | probe send <key> [key...] | probe drag x1 y1 x2 y2")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "alttab":
		// Hold Alt, tap Tab, release Alt — cycle to the next window.
		down := keybdInput{kind: inputKeyboard, wVK: vkByName["alt"]}
		up := keybdInput{kind: inputKeyboard, wVK: vkByName["alt"], flags: keyEventKeyUp}
		procSendInput.Call(1, uintptr(unsafe.Pointer(&down)), unsafe.Sizeof(down))
		time.Sleep(80 * time.Millisecond)
		sendKey(vkByName["tab"])
		time.Sleep(80 * time.Millisecond)
		procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
		fmt.Println("alttab")
	case "combo":
		// probe combo <mod> <key> [key2...]: hold modifier, tap keys, release.
		if len(os.Args) < 4 {
			fmt.Println("combo needs a modifier and at least one key")
			return
		}
		modVK, ok := vkByName[os.Args[2]]
		if !ok {
			fmt.Println("unknown modifier:", os.Args[2])
			return
		}
		down := keybdInput{kind: inputKeyboard, wVK: modVK}
		up := keybdInput{kind: inputKeyboard, wVK: modVK, flags: keyEventKeyUp}
		procSendInput.Call(1, uintptr(unsafe.Pointer(&down)), unsafe.Sizeof(down))
		time.Sleep(80 * time.Millisecond)
		for _, name := range os.Args[3:] {
			vk, ok := vkByName[name]
			if !ok {
				fmt.Println("unknown key:", name)
				procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
				return
			}
			sendKey(vk)
			time.Sleep(120 * time.Millisecond)
		}
		time.Sleep(80 * time.Millisecond)
		procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
		fmt.Println("combo", os.Args[2], strings.Join(os.Args[3:], "+"))
	case "send":
		for _, name := range os.Args[2:] {
			vk, ok := vkByName[name]
			if !ok {
				fmt.Println("unknown key:", name)
				os.Exit(2)
			}
			sendKey(vk)
			fmt.Println("sent", name)
			time.Sleep(120 * time.Millisecond)
		}
	case "rect":
		// probe rect <title>: restore, foreground and print the window rect.
		title, _ := syscall.UTF16PtrFromString(os.Args[2])
		h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
		if h == 0 {
			fmt.Println("not-found")
			return
		}
		procShowWindow.Call(h, swRestore)
		procSwitchTo.Call(h, 1)
		time.Sleep(400 * time.Millisecond)
		var r rect
		procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
		fmt.Printf("rect %d %d %d %d\n", r.L, r.T, r.R, r.B)
	case "move":
		// probe move <title> x y w h: restore + move/resize the window.
		if len(os.Args) != 7 {
			fmt.Println("move needs title x y w h")
			return
		}
		title, _ := syscall.UTF16PtrFromString(os.Args[2])
		h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
		if h == 0 {
			fmt.Println("not-found")
			return
		}
		procShowWindow.Call(h, swRestore)
		v := make([]int, 4)
		for i := range v {
			v[i], _ = strconv.Atoi(os.Args[3+i])
		}
		procMoveWindow.Call(h, uintptr(v[0]), uintptr(v[1]), uintptr(v[2]), uintptr(v[3]), 1)
		procSwitchTo.Call(h, 1)
		time.Sleep(400 * time.Millisecond)
		fmt.Println("moved")
	case "click":
		// probe click x y: absolute-position click in physical pixels.
		if len(os.Args) != 4 {
			fmt.Println("click needs 2 coords")
			return
		}
		x, _ := strconv.Atoi(os.Args[2])
		y, _ := strconv.Atoi(os.Args[3])
		setCursor(x, y)
		time.Sleep(150 * time.Millisecond)
		mouseFlag(mouseLeftDown)
		time.Sleep(120 * time.Millisecond)
		mouseFlag(mouseLeftUp)
		fmt.Println("clicked")
	case "drag":
		if len(os.Args) != 6 {
			fmt.Println("drag needs 4 coords")
			os.Exit(2)
		}
		v := make([]int, 4)
		for i := range v {
			v[i], _ = strconv.Atoi(os.Args[2+i])
		}
		sendDrag(v[0], v[1], v[2], v[3])
		fmt.Println("dragged")
	case "hover":
		// probe hover x y: move the cursor there without clicking.
		if len(os.Args) != 4 {
			fmt.Println("hover needs 2 coords")
			return
		}
		x, _ := strconv.Atoi(os.Args[2])
		y, _ := strconv.Atoi(os.Args[3])
		setCursor(x, y)
		time.Sleep(120 * time.Millisecond)
		// Jitter through the injected move stream: some windows only react
		// to real move events, not to cursor warps.
		sendMouseMove(3, 0)
		time.Sleep(80 * time.Millisecond)
		sendMouseMove(-3, 0)
		fmt.Println("hovered")
	case "wfp":
		// probe wfp x y: raw WindowFromPoint test.
		if len(os.Args) != 4 {
			fmt.Println("wfp needs 2 coords")
			return
		}
		x, _ := strconv.Atoi(os.Args[2])
		y, _ := strconv.Atoi(os.Args[3])
		p := pointW{X: int32(x), Y: int32(y)}
		var cur point
		user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&cur)))
		// WindowFromPoint(POINT) passes POINT BY VALUE on x64: the 8-byte
		// struct rides in RCX, low dword X, high dword Y. Passing a pointer
		// makes the API read the address as coordinates and always miss.
		arg := uintptr(uint64(uint32(p.X)) | uint64(uint32(p.Y))<<32)
		fg, _, _ := user32.NewProc("GetForegroundWindow").Call()
		h, r2, err := procWFP.Call(arg)
		var buf [128]uint16
		procGetWindowText.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		var cls [64]uint16
		procGetClassName.Call(h, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
		var fbuf [64]uint16
		procGetWindowText.Call(fg, uintptr(unsafe.Pointer(&fbuf[0])), uintptr(len(fbuf)))
		fmt.Printf("cursor=(%d,%d) fg=0x%x(%q) wfp=0x%x r2=%v err=%v title=%q class=%q\n",
			cur.X, cur.Y, fg, syscall.UTF16ToString(fbuf[:]), h, r2, err,
			syscall.UTF16ToString(buf[:]), syscall.UTF16ToString(cls[:]))
	case "find":
		title, _ := syscall.UTF16PtrFromString(os.Args[2])
		h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
		if h == 0 {
			fmt.Println("not-found")
			return
		}
		hung, _, _ := procIsHungAppWin.Call(h)
		vis, _, _ := procIsWindowVis.Call(h)
		fmt.Printf("found hwnd=0x%x visible=%v hung=%v\n", h, vis != 0, hung != 0)
	case "list":
		pid, _ := strconv.Atoi(os.Args[2])
		cb := windows.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
			var wpid uint32
			procGetWindowTID.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
			if int(wpid) != pid {
				return 1
			}
			buf := make([]uint16, 256)
			procGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
			title := syscall.UTF16ToString(buf)
			hung, _, _ := procIsHungAppWin.Call(hwnd)
			vis, _, _ := procIsWindowVis.Call(hwnd)
			fmt.Printf("hwnd=0x%x visible=%v hung=%v title=%q\n", hwnd, vis != 0, hung != 0, title)
			return 1
		})
		procEnumWindows.Call(cb, 0)
	}
}
