package clipboard

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfDIB         = 8
	cfUnicodeText = 13
	gmEMMoveable  = 0x0002
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard    = user32.NewProc("OpenClipboard")
	procCloseClipboard   = user32.NewProc("CloseClipboard")
	procEmptyClipboard   = user32.NewProc("EmptyClipboard")
	procSetClipboardData = user32.NewProc("SetClipboardData")
	procGetClipboardData = user32.NewProc("GetClipboardData")
	procIsClipboardFmt   = user32.NewProc("IsClipboardFormatAvailable")
	procRegisterClipFmt  = user32.NewProc("RegisterClipboardFormatW")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	procGlobalFree       = kernel32.NewProc("GlobalFree")
	procGlobalSize       = kernel32.NewProc("GlobalSize")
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

type windowsWriter struct{}

func newWindowsReader() Reader { return &windowsReader{} }

func newWindowsWriter() Writer { return &windowsWriter{} }

// openClipboard opens the clipboard with retries. The clipboard can only be
// open by one window at a time — including our own listener thread while it
// is mid-grab — so a single failing attempt would surface as a mysterious
// intermittent "copy failed" (finishCopy's transient dead key/button).
func openClipboard() bool {
	for i := 0; i < 12; i++ {
		if ok, _, _ := procOpenClipboard.Call(0); ok != 0 {
			return true
		}
		time.Sleep(30 * time.Millisecond)
	}
	return false
}

func (w *windowsWriter) WriteImage(img image.Image) error {
	if img == nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		return fmt.Errorf("无法复制空图片")
	}
	if !openClipboard() {
		return fmt.Errorf("无法打开剪贴板")
	}
	defer procCloseClipboard.Call()
	if ok, _, _ := procEmptyClipboard.Call(); ok == 0 {
		return fmt.Errorf("无法清空剪贴板")
	}
	if err := w.writePNG(img); err != nil {
		return err
	}
	return w.writeDIB(img)
}

func (w *windowsWriter) writePNG(img image.Image) error {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return err
	}
	format, _, _ := procRegisterClipFmt.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("PNG"))))
	return w.setData(uint32(format), buf.Bytes())
}

func (w *windowsWriter) writeDIB(img image.Image) error {
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()
	rowBytes := width * 4
	headerSize := uint32(unsafe.Sizeof(bitmapInfoHeader{}))
	total := int(headerSize) + rowBytes*height

	handle, _, _ := procGlobalAlloc.Call(gmEMMoveable, uintptr(total))
	if handle == 0 {
		return fmt.Errorf("无法分配剪贴板内存")
	}
	ptr, _, _ := procGlobalLock.Call(handle)
	if ptr == 0 {
		return fmt.Errorf("无法锁定剪贴板内存")
	}
	buf := (*[1 << 30]byte)(unsafe.Pointer(ptr))[:total:total]
	hdr := bitmapInfoHeader{
		Size:        headerSize,
		Width:       int32(width),
		Height:      int32(height), // positive = bottom-up DIB
		Planes:      1,
		BitCount:    32,
		Compression: 0, // BI_RGB
		SizeImage:   uint32(rowBytes * height),
	}
	copy(buf[:headerSize], unsafe.Slice((*byte)(unsafe.Pointer(&hdr)), headerSize))
	pixels := buf[headerSize:]
	for y := 0; y < height; y++ {
		srcY := b.Min.Y + (height - 1 - y)
		dst := pixels[y*rowBytes : (y+1)*rowBytes]
		for x := 0; x < width; x++ {
			r, g, bl, a := img.At(b.Min.X+x, srcY).RGBA()
			dst[x*4] = byte(bl >> 8)
			dst[x*4+1] = byte(g >> 8)
			dst[x*4+2] = byte(r >> 8)
			dst[x*4+3] = byte(a >> 8)
		}
	}
	procGlobalUnlock.Call(handle)
	return w.setHandle(cfDIB, handle)
}

// setData takes ownership of an HGLOBAL handle; on failure it frees it.
func (w *windowsWriter) setData(format uint32, data []byte) error {
	handle, _, _ := procGlobalAlloc.Call(gmEMMoveable, uintptr(len(data)))
	if handle == 0 {
		return fmt.Errorf("无法分配剪贴板内存")
	}
	ptr, _, _ := procGlobalLock.Call(handle)
	if ptr == 0 {
		return fmt.Errorf("无法锁定剪贴板内存")
	}
	copy((*[1 << 30]byte)(unsafe.Pointer(ptr))[:len(data):len(data)], data)
	procGlobalUnlock.Call(handle)
	return w.setHandle(format, handle)
}

func (w *windowsWriter) setHandle(format uint32, handle uintptr) error {
	ret, _, _ := procSetClipboardData.Call(uintptr(format), handle)
	if ret == 0 {
		procGlobalFree.Call(handle)
		return fmt.Errorf("写入剪贴板格式 %d 失败", format)
	}
	return nil
}

// WriteText puts plain text on the clipboard.
func (w *windowsWriter) WriteText(text string) error {
	if !openClipboard() {
		return fmt.Errorf("无法打开剪贴板")
	}
	defer procCloseClipboard.Call()
	if ok, _, _ := procEmptyClipboard.Call(); ok == 0 {
		return fmt.Errorf("无法清空剪贴板")
	}
	// UTF16FromString returns the encoding including the terminating NUL;
	// sizing by len(text) (UTF-8 bytes) would overrun the allocation for
	// any non-ASCII text.
	u16, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	data := unsafe.Slice((*byte)(unsafe.Pointer(&u16[0])), len(u16)*2)
	return w.setData(cfUnicodeText, data)
}

// windowsReader implements Reader.
type windowsReader struct{}

func (w *windowsReader) ReadText() (string, bool) {
	if avail, _, _ := procIsClipboardFmt.Call(cfUnicodeText); avail == 0 {
		return "", false
	}
	if !openClipboard() {
		return "", false
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", false
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", false
	}
	defer procGlobalUnlock.Call(h)
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 {
		return "", false
	}
	buf := (*[1 << 29]uint16)(unsafe.Pointer(ptr))[:size/2:size/2]
	end := 0
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	return windows.UTF16ToString(buf[:end]), true
}

func (w *windowsReader) ReadImage() (*image.RGBA, bool) {
	if avail, _, _ := procIsClipboardFmt.Call(cfDIB); avail == 0 {
		return nil, false
	}
	if !openClipboard() {
		return nil, false
	}
	raw, ok := w.readDIBBytes()
	procCloseClipboard.Call()
	if !ok {
		return nil, false
	}
	return dibToImage(raw)
}

// readDIBBytes snapshots the CF_DIB payload into a plain byte slice. It must
// run with the clipboard open; keeping the open window as short as a memcpy
// matters because the writer (and other apps) fail immediately while we hold
// the lock — the slow per-pixel conversion happens outside, in dibToImage.
func (w *windowsReader) readDIBBytes() ([]byte, bool) {
	h, _, _ := procGetClipboardData.Call(cfDIB)
	if h == 0 {
		return nil, false
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return nil, false
	}
	defer procGlobalUnlock.Call(h)
	size, _, _ := procGlobalSize.Call(h)
	if size < unsafe.Sizeof(bitmapInfoHeader{}) {
		return nil, false
	}
	buf := (*[1 << 30]byte)(unsafe.Pointer(ptr))[:size:size]
	out := make([]byte, size)
	copy(out, buf)
	return out, true
}

// dibToImage converts a raw 32-bit BI_RGB DIB into an RGBA image. Runs with
// no clipboard held.
func dibToImage(raw []byte) (*image.RGBA, bool) {
	// Parse with encoding/binary: casting &raw[0] to *bitmapInfoHeader
	// trips go vet's unsafe.Pointer check on Go-allocated memory.
	width, height := int(int32(binary.LittleEndian.Uint32(raw[4:]))), int(int32(binary.LittleEndian.Uint32(raw[8:])))
	bitCount := binary.LittleEndian.Uint16(raw[14:])
	compression := binary.LittleEndian.Uint32(raw[16:])
	if bitCount != 32 || compression != 0 {
		// Only 32-bit BI_RGB DIBs are handled; other formats are ignored.
		return nil, false
	}
	if width <= 0 || height <= 0 || width*height*4 > len(raw) {
		return nil, false
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	rowBytes := width * 4
	pixels := raw[unsafe.Sizeof(bitmapInfoHeader{}):]
	bottomUp := int32(binary.LittleEndian.Uint32(raw[8:])) > 0
	for y := 0; y < height; y++ {
		srcY := y
		if bottomUp {
			srcY = height - 1 - y
		}
		src := pixels[srcY*rowBytes : (srcY+1)*rowBytes]
		dst := img.Pix[y*img.Stride : y*img.Stride+rowBytes]
		for i := 0; i < rowBytes; i += 4 {
			dst[i] = src[i+2]
			dst[i+1] = src[i+1]
			dst[i+2] = src[i]
			dst[i+3] = 255
		}
	}
	return img, true
}
