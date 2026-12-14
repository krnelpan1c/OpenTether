package tray

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// renderIconRGBA draws a crisp 32x32 OpenTether tray icon.
// If template is true, it draws a monochrome black silhouette on transparency
// (for macOS NSImage template tinting); otherwise it draws the teal brand badge
// with an optional status indicator dot.
func renderIconRGBA(state State, template bool) *image.RGBA {
	const size = 32
	img := image.NewRGBA(image.Rect(0, 0, size, size))

	bg := color.RGBA{0x00, 0x69, 0x6b, 0xff}
	fg := color.RGBA{0xff, 0xff, 0xff, 0xff}
	if template {
		bg = color.RGBA{0, 0, 0, 0}
		fg = color.RGBA{0, 0, 0, 0xff}
	}

	// Rounded square background for color icons.
	if !template {
		fillRoundedRect(img, 1, 1, size-2, size-2, 8, bg)
	}

	// Phone body outline (left side of icon).
	strokeRoundedRect(img, 7, 7, 17, 25, 2.5, 1.8, fg)
	// Home/indicator dot near bottom of phone.
	fillCircle(img, 12, 22, 1.3, fg)

	// Two wireless arcs to the right of the phone.
	strokeArc(img, 17.5, 16, 4.5, -0.85, 0.85, 1.8, fg)
	strokeArc(img, 17.5, 16, 8.2, -0.85, 0.85, 1.8, fg)

	// Status badge dot in bottom-right corner for color icons.
	if !template && state != StateIdle {
		var dot color.RGBA
		switch state {
		case StateConnected:
			dot = color.RGBA{0x38, 0xe0, 0x89, 0xff}
		case StateConnecting:
			dot = color.RGBA{0xf4, 0xbe, 0x5e, 0xff}
		case StateError:
			dot = color.RGBA{0xff, 0x5c, 0x5c, 0xff}
		}
		fillCircle(img, 25.5, 25.5, 5.2, color.RGBA{0x10, 0x14, 0x14, 0xff})
		fillCircle(img, 25.5, 25.5, 3.8, dot)
	} else if template && state == StateConnected {
		// Subtle solid dot in top-right for macOS template connected state.
		fillCircle(img, 26.5, 6.5, 2.5, fg)
	}

	return img
}

func renderIconPNG(state State, template bool) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, renderIconRGBA(state, template))
	return buf.Bytes()
}

// renderIconARGB32 returns network-byte-order ARGB pixels for Linux SNI IconPixmap.
func renderIconARGB32(state State) (int32, int32, []byte) {
	img := renderIconRGBA(state, false)
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, w*h*4)
	i := 0
	for y := range h {
		for x := range w {
			c := img.RGBAAt(x, y)
			out[i] = c.A
			out[i+1] = c.R
			out[i+2] = c.G
			out[i+3] = c.B
			i += 4
		}
	}
	return int32(w), int32(h), out
}

func blendPixel(img *image.RGBA, x, y int, c color.RGBA, alpha float64) {
	if !image.Pt(x, y).In(img.Bounds()) || alpha <= 0 {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	a := (float64(c.A) / 255.0) * alpha
	dst := img.RGBAAt(x, y)
	da := float64(dst.A) / 255.0
	outA := a + da*(1-a)
	if outA <= 0 {
		return
	}
	mix := func(sc, dc uint8) uint8 {
		v := (float64(sc)*a + float64(dc)*da*(1-a)) / outA
		return uint8(math.Round(math.Max(0, math.Min(255, v))))
	}
	img.SetRGBA(x, y, color.RGBA{
		R: mix(c.R, dst.R),
		G: mix(c.G, dst.G),
		B: mix(c.B, dst.B),
		A: uint8(math.Round(outA * 255)),
	})
}

func fillCircle(img *image.RGBA, cx, cy, r float64, c color.RGBA) {
	for y := int(math.Floor(cy - r - 1)); y <= int(math.Ceil(cy + r + 1)); y++ {
		for x := int(math.Floor(cx - r - 1)); x <= int(math.Ceil(cx + r + 1)); x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			if d <= r+0.5 {
				blendPixel(img, x, y, c, math.Min(1, r+0.5-d))
			}
		}
	}
}

func roundedRectSDF(px, py, x0, y0, x1, y1, r float64) float64 {
	cx := (x0 + x1) / 2
	cy := (y0 + y1) / 2
	hx := (x1-x0)/2 - r
	hy := (y1-y0)/2 - r
	dx := math.Abs(px-cx) - hx
	dy := math.Abs(py-cy) - hy
	out := math.Hypot(math.Max(dx, 0), math.Max(dy, 0))
	in := math.Min(math.Max(dx, dy), 0)
	return out + in - r
}

func fillRoundedRect(img *image.RGBA, x0, y0, x1, y1, r float64, c color.RGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			d := roundedRectSDF(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, r)
			if d <= 0.5 {
				blendPixel(img, x, y, c, math.Min(1, 0.5-d))
			}
		}
	}
}

func strokeRoundedRect(img *image.RGBA, x0, y0, x1, y1, r, width float64, c color.RGBA) {
	half := width / 2
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			d := math.Abs(roundedRectSDF(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, r)) - half
			if d <= 0.6 {
				blendPixel(img, x, y, c, math.Min(1, 0.6-d))
			}
		}
	}
}

func strokeArc(img *image.RGBA, cx, cy, r, a0, a1, width float64, c color.RGBA) {
	half := width / 2
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dx := float64(x) + 0.5 - cx
			dy := float64(y) + 0.5 - cy
			ang := math.Atan2(dy, dx)
			if ang < a0 || ang > a1 {
				continue
			}
			d := math.Abs(math.Hypot(dx, dy)-r) - half
			if d <= 0.6 {
				blendPixel(img, x, y, c, math.Min(1, 0.6-d))
			}
		}
	}
}
