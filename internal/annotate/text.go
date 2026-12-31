package annotate

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"fluidsnip/internal/fonts"
)

// DefaultFont is the family used when a shape does not name one. Microsoft
// YaHei ships with every Windows and covers CJK text.
const DefaultFont = "Microsoft YaHei"

var (
	fontMu    sync.Mutex
	fileFonts = make(map[string]*opentype.Font) // file path -> parsed font
	badFiles  = make(map[string]bool)           // file path -> parse failed
	sizeFaces = make(map[string]font.Face)      // file|size -> face
)

// face returns a font face for family at the given pixel size, falling back to
// the default family when the requested one cannot be loaded.
func face(family string, size int) (font.Face, error) {
	fontMu.Lock()
	defer fontMu.Unlock()
	if f, ok := faceLocked(family, size); ok {
		return f, nil
	}
	if f, ok := faceLocked(DefaultFont, size); ok {
		return f, nil
	}
	return nil, fmt.Errorf("无法加载字体 %q", family)
}

func faceLocked(family string, size int) (font.Face, bool) {
	if family == "" {
		family = DefaultFont
	}
	path, err := fonts.File(family)
	if err != nil {
		return nil, false
	}
	key := path + "|" + fmt.Sprint(size)
	if f, ok := sizeFaces[key]; ok {
		return f, true
	}
	src, ok := parsedFont(path)
	if !ok {
		return nil, false
	}
	f, err := opentype.NewFace(src, &opentype.FaceOptions{
		Size:    float64(size),
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, false
	}
	sizeFaces[key] = f
	return f, true
}

func parsedFont(path string) (*opentype.Font, bool) {
	if f, ok := fileFonts[path]; ok {
		return f, true
	}
	if badFiles[path] {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		badFiles[path] = true
		return nil, false
	}
	f, err := parseFontData(data)
	if err != nil {
		badFiles[path] = true
		return nil, false
	}
	fileFonts[path] = f
	return f, true
}

// parseFontData parses TrueType/OpenType data, taking the first face of a
// collection (.ttc).
func parseFontData(data []byte) (*opentype.Font, error) {
	if f, err := opentype.Parse(data); err == nil {
		return f, nil
	}
	collection, err := opentype.ParseCollection(data)
	if err != nil {
		return nil, fmt.Errorf("解析字体失败: %w", err)
	}
	f, err := collection.Font(0)
	if err != nil {
		return nil, fmt.Errorf("读取字体集合失败: %w", err)
	}
	return f, nil
}

// MeasureText returns the widest single-line pixel width of text rendered
// with family at size. Newlines split the measurement into lines; failures
// return 0 so callers can skip empty or broken text.
func MeasureText(family string, size int, text string) int {
	if text == "" {
		return 0
	}
	f, err := face(family, size)
	if err != nil {
		return 0
	}
	w := fixed.Int26_6(0)
	for _, line := range strings.Split(text, "\n") {
		if lw := font.MeasureString(f, line); lw > w {
			w = lw
		}
	}
	return w.Ceil()
}

// LineHeight is the vertical pixel advance between consecutive text lines.
func LineHeight(size int) int {
	if size < 1 {
		size = 24
	}
	return size * 13 / 10
}

// TextSize returns the rendered pixel width and height of possibly
// multi-line text: the widest line and lines × LineHeight.
func TextSize(family string, size int, text string) (int, int) {
	lines := max(1, strings.Count(text, "\n")+1)
	return MeasureText(family, size, text), lines * LineHeight(size)
}

// PreviewText rasterises text at physical pixel size onto a transparent
// canvas, used by the UI to show live text exactly as it will commit.
// Newlines produce multiple lines laid out with LineHeight.
func PreviewText(family string, size int, text string, c color.NRGBA) *image.RGBA {
	if text == "" || size < 1 {
		return nil
	}
	width, height := TextSize(family, size, text)
	if width <= 0 {
		width = 8
	}
	out := image.NewRGBA(image.Rect(0, 0, width+8, height+8))
	drawText(out, Point{X: 2, Y: 2}, text, c, family, size)
	return out
}
