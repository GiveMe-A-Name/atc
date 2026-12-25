package tui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Render a small, transparent mask on a fixed cell grid. The terminal scales
// it to the current cell size, including on HiDPI screens.
const cellW, cellH = 8, 18

type cardBlur struct {
	cache map[string]string
	wide  font.Face
}

func newCardBlur() *cardBlur {
	return &cardBlur{cache: make(map[string]string)}
}

func wideFace() font.Face {
	for _, path := range []string{"/System/Library/Fonts/Hiragino Sans GB.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc", "/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		c, err := opentype.ParseCollection(data)
		if err != nil {
			continue
		}
		f, err := c.Font(0)
		if err != nil {
			continue
		}
		face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 14, DPI: 72})
		if err == nil {
			return face
		}
	}
	return basicfont.Face7x13
}

func (b *cardBlur) mask(text string, cols int) string {
	if data, ok := b.cache[text]; ok {
		return data
	}
	mask := image.NewAlpha(image.Rect(0, 0, cellW*cols, cellH))
	d := font.Drawer{Dst: mask, Src: image.White}
	x := 0
	for g := uniseg.NewGraphemes(text); g.Next(); {
		d.Face = basicfont.Face7x13
		if g.Width() > 1 {
			if b.wide == nil {
				b.wide = wideFace()
			}
			d.Face = b.wide
		}
		d.Dot = fixed.P(x, 14)
		d.DrawString(g.Str())
		x += g.Width() * cellW
	}
	// Separable 17-tap binomial Gaussian approximation, sigma 2 pixels.
	tmp := image.NewAlpha(mask.Rect)
	for pass := 0; pass < 2; pass++ {
		for y := 0; y < cellH; y++ {
			for x := 0; x < mask.Stride; x++ {
				sum := 0
				for k, w := range [...]int{1, 16, 120, 560, 1820, 4368, 8008, 11440, 12870, 11440, 8008, 4368, 1820, 560, 120, 16, 1} {
					xx, yy := x, y
					if pass == 0 {
						xx += k - 8
					} else {
						yy += k - 8
					}
					sum += int(mask.AlphaAt(xx, yy).A) * w
				}
				tmp.Pix[y*tmp.Stride+x] = byte(sum >> 16)
			}
		}
		mask, tmp = tmp, mask
	}
	palette := make(color.Palette, 256)
	for i := range palette {
		palette[i] = color.NRGBA{158, 150, 144, uint8(i * 56 / 100)}
	}
	img := &image.Paletted{Pix: mask.Pix, Stride: mask.Stride, Rect: mask.Rect, Palette: palette}
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return ""
	}
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	if len(b.cache) >= 128 {
		clear(b.cache)
	}
	b.cache[text] = data
	return data
}

// Give each screen row a stable ID so Bubble Tea's line diff can replace
// just that image, including when the cursor moves or a dialog opens.
func (m Model) blurLine(row int, text string) {
	cols := lipgloss.Width(text)
	if cols == 0 {
		return
	}
	data := m.blur.mask(text, cols)
	var s strings.Builder
	s.WriteString(ansi.CursorHorizontalAbsolute(7))
	opts := fmt.Sprintf("a=T,f=100,i=%d,c=%d,r=1,C=1,", row, cols)
	for len(data) > 0 {
		n := min(4096, len(data))
		more := "0"
		if n < len(data) {
			more = "1"
		}
		s.WriteString(ansi.KittyGraphics([]byte(data[:n]), opts+"q=2,m="+more))
		opts = ""
		data = data[n:]
	}
	s.WriteByte('\r')
	m.images[row] = s.String()
}

func (m Model) paintImages(board string) string {
	lines := strings.Split(board, "\n")
	for i, line := range lines {
		row := i + 1
		lines[i] = ansi.KittyGraphics(nil, fmt.Sprintf("a=d,d=I,i=%d,q=2", row)) + m.images[row] + line
	}
	// On shrink Ghostty reflows old placements into the smaller viewport.
	// Retire IDs whose rows no longer exist, even if a frame was skipped.
	var prefix strings.Builder
	prefix.WriteString(ansi.KittyKeyboard(boardKeyFlags, 1))
	for row := len(lines) + 1; row <= m.maxRows; row++ {
		prefix.WriteString(ansi.KittyGraphics(nil, fmt.Sprintf("a=d,d=I,i=%d,q=2", row)))
	}
	return prefix.String() + strings.Join(lines, "\n")
}
