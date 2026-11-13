package web

import (
	"fmt"
	"html/template"
	"strings"

	"rsc.io/qr"
)

// qrQuietZone is the blank border, in modules, that scanners need around a
// QR code.
const qrQuietZone = 4

// qrSVG draws text as a QR code: an SVG one unit per module, scaled by its
// viewBox, with the dark modules as a single path of horizontal runs. Colours
// are fill attributes and nothing carries a style, so it passes the CSP. The
// code stays black on white whatever the theme, as scanners expect.
func qrSVG(text string) (template.HTML, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", fmt.Errorf("qr code: %w", err)
	}
	side := code.Size + 2*qrQuietZone

	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="QR code of the access key">`, side, side)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, side, side)
	b.WriteString(`<path fill="#000000" d="`)
	for y := range code.Size {
		for x := 0; x < code.Size; {
			if !code.Black(x, y) {
				x++
				continue
			}
			start := x
			for x < code.Size && code.Black(x, y) {
				x++
			}
			run := x - start
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start+qrQuietZone, y+qrQuietZone, run, run)
		}
	}
	b.WriteString(`"/></svg>`)
	// security: the markup is built here from integers and fixed strings
	// only; nothing from text reaches it but the module grid.
	return template.HTML(b.String()), nil
}
