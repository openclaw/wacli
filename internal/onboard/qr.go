package onboard

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

// qrSVG renders the login code locally as an SVG of black squares, so the page
// never loads the code from any site.
func qrSVG(code string) (string, error) {
	c, err := qr.Encode(code, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 2
	size := c.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, size, size, size, size)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}
