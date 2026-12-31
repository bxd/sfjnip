package capture

import (
	"fmt"
	"image"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCVirtualScreen  = 78
	smCYVirtualScreen = 79
	srcCopy           = 0x00CC0020
	captureBlt        = 0x40000000
	biRGB             = 0
	dibRGBColors      = 0
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	gdi32                = windows.NewLazySystemDLL("gdi32.dll")
	procGetDpiForSystem  = user32.NewProc("GetDpiForSystem")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procGetDC            = user32.NewProc("GetDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procCreateCompDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompBmp    = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject     = gdi32.NewProc("SelectObject")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procDeleteDC         = gdi32.NewProc("DeleteDC")
	procBitBlt           = gdi32.NewProc("BitBlt")
	procGetDIBits        = gdi32.NewProc("GetDIBits")
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

type windowsCapturer struct {
	// Persistent GDI resources for frame-grabbing (video capture). They are
	// created once per area and reused so a recording allocates nothing
	// per frame. Guarded by mu; released by Close.
	mu       sync.Mutex
	grabDC   uintptr
	grabBmp  uintptr
	grabOld  uintptr
	grabArea Rect
}

func newWindowsCapturer() Capturer { return &windowsCapturer{} }

func (c *windowsCapturer) Bounds() Rect { return VirtualBounds() }

// VirtualBounds returns the physical pixel bounds of the whole virtual desktop.
func VirtualBounds() Rect {
	x, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := procGetSystemMetrics.Call(smCVirtualScreen)
	h, _, _ := procGetSystemMetrics.Call(smCYVirtualScreen)
	// The virtual screen origin is negative when a monitor sits left of /
	// above the primary. LazyProc returns uintptr, so reinterpret the low
	// 32 bits as signed or X becomes +4 billion instead of -2560.
	return Rect{X: int(int32(x)), Y: int(int32(y)), W: int(w), H: int(h)}
}

func (c *windowsCapturer) Scale() float64 {
	dpi, _, _ := procGetDpiForSystem.Call()
	if dpi < 96 {
		return 1
	}
	return float64(dpi) / 96.0
}

func (c *windowsCapturer) Capture(area Rect) (*image.RGBA, error) {
	if area.W <= 0 || area.H <= 0 {
		return nil, fmt.Errorf("截图区域无效: %+v", area)
	}
	desktop, _, _ := procGetDC.Call(0)
	if desktop == 0 {
		return nil, fmt.Errorf("无法获取桌面设备上下文")
	}
	defer procReleaseDC.Call(0, desktop)

	memDC, _, _ := procCreateCompDC.Call(desktop)
	if memDC == 0 {
		return nil, fmt.Errorf("无法创建内存设备上下文")
	}
	defer procDeleteDC.Call(memDC)

	bmp, _, _ := procCreateCompBmp.Call(desktop, uintptr(area.W), uintptr(area.H))
	if bmp == 0 {
		return nil, fmt.Errorf("无法创建兼容位图")
	}
	defer procDeleteObject.Call(bmp)

	old, _, _ := procSelectObject.Call(memDC, bmp)
	defer procSelectObject.Call(memDC, old)

	ok, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(area.W), uintptr(area.H),
		desktop, uintptr(area.X), uintptr(area.Y), srcCopy|captureBlt)
	if ok == 0 {
		return nil, fmt.Errorf("BitBlt 截图失败")
	}

	// Negative biHeight requests a top-down DIB, so rows arrive in image order.
	info := bitmapInfo{Header: bitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:       int32(area.W),
		Height:      -int32(area.H),
		Planes:      1,
		BitCount:    32,
		Compression: biRGB,
	}}
	pixels := make([]byte, area.W*area.H*4)
	res, _, _ := procGetDIBits.Call(memDC, bmp, 0, uintptr(area.H),
		uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&info)), dibRGBColors)
	if res == 0 {
		return nil, fmt.Errorf("GetDIBits 读取像素失败")
	}

	img := image.NewRGBA(image.Rect(0, 0, area.W, area.H))
	stride := area.W * 4
	for y := 0; y < area.H; y++ {
		src := pixels[y*stride : (y+1)*stride]
		dst := img.Pix[y*img.Stride : y*img.Stride+stride]
		for i := 0; i < stride; i += 4 {
			dst[i] = src[i+2]
			dst[i+1] = src[i+1]
			dst[i+2] = src[i]
			dst[i+3] = 255
		}
	}
	return img, nil
}

// FrameGrabber is the video-oriented capture capability: it fills a
// caller-owned buffer with BGRA rows, allocating nothing per frame. The
// record module type-asserts this optional interface; plain screenshot
// capture keeps using Capture.
type FrameGrabber interface {
	// CaptureBGRA blits area into buf (at least W*H*4 bytes, rows in image
	// order, exactly the rawvideo bgra layout ffmpeg's pipe input wants).
	CaptureBGRA(area Rect, buf []byte) error
	// Close releases the persistent GDI resources.
	Close()
}

// CaptureBGRA implements FrameGrabber with a reused memory DC and bitmap.
func (c *windowsCapturer) CaptureBGRA(area Rect, buf []byte) error {
	if area.W <= 0 || area.H <= 0 {
		return fmt.Errorf("截图区域无效: %+v", area)
	}
	need := area.W * area.H * 4
	if len(buf) < need {
		return fmt.Errorf("帧缓冲太小: %d < %d", len(buf), need)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureGrabDC(area); err != nil {
		return err
	}
	desktop, _, _ := procGetDC.Call(0)
	if desktop == 0 {
		return fmt.Errorf("无法获取桌面设备上下文")
	}
	defer procReleaseDC.Call(0, desktop)
	if ok, _, _ := procBitBlt.Call(c.grabDC, 0, 0, uintptr(area.W), uintptr(area.H),
		desktop, uintptr(area.X), uintptr(area.Y), srcCopy|captureBlt); ok == 0 {
		return fmt.Errorf("BitBlt 截图失败")
	}
	info := bitmapInfo{Header: bitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:       int32(area.W),
		Height:      -int32(area.H),
		Planes:      1,
		BitCount:    32,
		Compression: biRGB,
	}}
	// Same proven pattern as Capture: bitmap selected in grabDC, GetDIBits
	// with that DC. Top-down negative biHeight gives image-order rows.
	if res, _, _ := procGetDIBits.Call(c.grabDC, c.grabBmp, 0, uintptr(area.H),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&info)), dibRGBColors); res == 0 {
		return fmt.Errorf("GetDIBits 读取像素失败")
	}
	return nil
}

// ensureGrabDC creates the persistent memory DC + bitmap for area.
// c.mu must be held.
func (c *windowsCapturer) ensureGrabDC(area Rect) error {
	if c.grabDC != 0 && c.grabArea == area {
		return nil
	}
	c.releaseGrabLocked()
	desktop, _, _ := procGetDC.Call(0)
	if desktop == 0 {
		return fmt.Errorf("无法获取桌面设备上下文")
	}
	defer procReleaseDC.Call(0, desktop)
	memDC, _, _ := procCreateCompDC.Call(desktop)
	if memDC == 0 {
		return fmt.Errorf("无法创建内存设备上下文")
	}
	bmp, _, _ := procCreateCompBmp.Call(desktop, uintptr(area.W), uintptr(area.H))
	if bmp == 0 {
		procDeleteDC.Call(memDC)
		return fmt.Errorf("无法创建兼容位图")
	}
	old, _, _ := procSelectObject.Call(memDC, bmp)
	c.grabDC, c.grabBmp, c.grabOld, c.grabArea = memDC, bmp, old, area
	return nil
}

// releaseGrabLocked frees the persistent resources. c.mu must be held.
func (c *windowsCapturer) releaseGrabLocked() {
	if c.grabDC == 0 {
		return
	}
	procSelectObject.Call(c.grabDC, c.grabOld)
	procDeleteObject.Call(c.grabBmp)
	procDeleteDC.Call(c.grabDC)
	c.grabDC, c.grabBmp, c.grabOld = 0, 0, 0
	c.grabArea = Rect{}
}

// Close implements FrameGrabber.
func (c *windowsCapturer) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseGrabLocked()
}
