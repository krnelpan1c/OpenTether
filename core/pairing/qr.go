package pairing

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

// RenderSVG encodes text as a crisp self-contained QR SVG with a 4-module
// white quiet zone suitable for light and dark UI themes.
func RenderSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := code.Size
	total := n + quiet*2

	var path strings.Builder
	for y := range n {
		for x := range n {
			if code.Black(x, y) {
				fmt.Fprintf(&path, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	return fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="OpenTether pairing QR code"><rect width="100%%" height="100%%" fill="#ffffff"/><path fill="#111414" d="%s"/></svg>`,
		total, total, path.String(),
	), nil
}

// RenderTerminal encodes text as a compact UTF-8 half-block QR code for CLI
// terminals. Uses inverted colors (white quiet zone via ANSI reverse or light
// blocks) so phone cameras scan reliably on dark terminals.
func RenderTerminal(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 2
	n := code.Size
	total := n + quiet*2
	isWhite := func(x, y int) bool {
		qx, qy := x-quiet, y-quiet
		if qx < 0 || qy < 0 || qx >= n || qy >= n {
			return true
		}
		return !code.Black(qx, qy)
	}

	var b strings.Builder
	for y := 0; y < total; y += 2 {
		for x := range total {
			top := isWhite(x, y)
			bot := true
			if y+1 < total {
				bot = isWhite(x, y+1)
			}
			switch {
			case top && bot:
				b.WriteString("█")
			case top && !bot:
				b.WriteString("▀")
			case !top && bot:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		b.WriteByte('\n')
	}
	return b.String(), nil
}
