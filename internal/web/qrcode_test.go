package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"rsc.io/qr"
)

var (
	qrViewBox = regexp.MustCompile(`viewBox="0 0 (\d+) (\d+)"`)
	qrPath    = regexp.MustCompile(`<path fill="#000000" d="([^"]*)"/>`)
	qrRun     = regexp.MustCompile(`M(\d+) (\d+)h(\d+)v1h-(\d+)z`)
)

// drawnGrid rebuilds the module grid an SVG from qrSVG draws, side modules
// square, failing on anything in the path that is not a run.
func drawnGrid(t *testing.T, svg string, side int) [][]bool {
	t.Helper()
	m := qrPath.FindStringSubmatch(svg)
	if m == nil {
		t.Fatalf("no path in %s", svg)
	}
	runs := qrRun.FindAllStringSubmatch(m[1], -1)
	var consumed strings.Builder
	grid := make([][]bool, side)
	for y := range grid {
		grid[y] = make([]bool, side)
	}
	for _, run := range runs {
		consumed.WriteString(run[0])
		x, _ := strconv.Atoi(run[1])
		y, _ := strconv.Atoi(run[2])
		n, _ := strconv.Atoi(run[3])
		back, _ := strconv.Atoi(run[4])
		if n < 1 || n != back || y >= side || x+n > side {
			t.Fatalf("run %q is malformed or outside the %d-module square", run[0], side)
		}
		for i := range n {
			if grid[y][x+i] {
				t.Fatalf("run %q draws a module twice", run[0])
			}
			grid[y][x+i] = true
		}
	}
	if consumed.String() != m[1] {
		t.Fatalf("path holds more than runs: %q", m[1])
	}
	return grid
}

func TestQRSVGDrawsTheCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
	}{
		{name: "an access key", text: "inu_" + strings.Repeat("0f", 32)},
		{name: "one character", text: "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svg, err := qrSVG(tt.text)
			if err != nil {
				t.Fatalf("qrSVG: %v", err)
			}
			code, err := qr.Encode(tt.text, qr.M)
			if err != nil {
				t.Fatalf("qr.Encode: %v", err)
			}
			side := code.Size + 2*qrQuietZone
			want := strconv.Itoa(side)
			if m := qrViewBox.FindStringSubmatch(string(svg)); m == nil || m[1] != want || m[2] != want {
				t.Errorf("viewBox %v, want a %d-unit square", m, side)
			}

			grid := drawnGrid(t, string(svg), side)
			// Black is false outside the code, so the quiet zone must be blank.
			for y := range side {
				for x := range side {
					if wantDark := code.Black(x-qrQuietZone, y-qrQuietZone); grid[y][x] != wantDark {
						t.Fatalf("module (%d, %d) dark = %v, want %v", x, y, grid[y][x], wantDark)
					}
				}
			}

			for _, attr := range []string{`shape-rendering="crispEdges"`, `role="img"`, `aria-label="`, `fill="#ffffff"`} {
				if !strings.Contains(string(svg), attr) {
					t.Errorf("svg is missing %s", attr)
				}
			}
			if strings.Contains(string(svg), "style") {
				t.Error("svg carries a style, which the CSP refuses")
			}
			if len(tt.text) > 1 && strings.Contains(string(svg), tt.text) {
				t.Error("svg holds the text itself, not only its code")
			}
		})
	}
}
