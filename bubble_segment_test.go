package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func drawFilledRect(img *image.NRGBA, r image.Rectangle, c color.NRGBA) {
	clipped := r.Intersect(img.Bounds())
	for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
		for x := clipped.Min.X; x < clipped.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

func drawRectOutline(img *image.NRGBA, r image.Rectangle, c color.NRGBA, thickness int) {
	clipped := r.Intersect(img.Bounds())
	if clipped.Empty() || thickness <= 0 {
		return
	}
	for t := 0; t < thickness; t++ {
		x0 := clipped.Min.X + t
		x1 := clipped.Max.X - 1 - t
		y0 := clipped.Min.Y + t
		y1 := clipped.Max.Y - 1 - t
		if x0 > x1 || y0 > y1 {
			break
		}
		for x := x0; x <= x1; x++ {
			img.SetNRGBA(x, y0, c)
			img.SetNRGBA(x, y1, c)
		}
		for y := y0; y <= y1; y++ {
			img.SetNRGBA(x0, y, c)
			img.SetNRGBA(x1, y, c)
		}
	}
}

func blendPixel(dst *image.NRGBA, x, y int, tint color.NRGBA, alpha float64) {
	if !image.Pt(x, y).In(dst.Bounds()) {
		return
	}
	base := dst.NRGBAAt(x, y)
	inv := 1.0 - alpha
	dst.SetNRGBA(x, y, color.NRGBA{
		R: uint8(math.Round(float64(base.R)*inv + float64(tint.R)*alpha)),
		G: uint8(math.Round(float64(base.G)*inv + float64(tint.G)*alpha)),
		B: uint8(math.Round(float64(base.B)*inv + float64(tint.B)*alpha)),
		A: 255,
	})
}

func TestAnalyzeBubbleRegionSolidOvalWhite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 260, 260))
	// Noisy surrounding artwork outside the oval
	for y := 0; y < 260; y++ {
		for x := 0; x < 260; x++ {
			v := uint8(90)
			if (x+y)%6 < 3 {
				v = 175
			}
			img.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
		}
	}

	cx, cy := 130.0, 130.0
	rx, ry := 70.0, 95.0
	var borderPts []image.Point
	for y := 20; y <= 240; y++ {
		for x := 40; x <= 220; x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			d := dx*dx + dy*dy
			if d <= 0.90 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else if d <= 1.04 {
				img.SetNRGBA(x, y, color.NRGBA{R: 18, G: 18, B: 18, A: 255})
				borderPts = append(borderPts, image.Pt(x, y))
			}
		}
	}

	// Interior vertical text strokes well inside the oval
	strokeRects := []image.Rectangle{
		image.Rect(102, 72, 114, 182),
		image.Rect(124, 68, 136, 186),
		image.Rect(146, 76, 158, 178),
	}
	for _, sr := range strokeRects {
		drawFilledRect(img, sr, color.NRGBA{R: 16, G: 16, B: 16, A: 255})
	}

	rawRect := image.Rect(52, 28, 208, 232)
	res := AnalyzeBubbleRegion(img, rawRect)

	if res.Kind != BubbleKindSolid {
		t.Fatalf("expected solid bubble, got %s (bgRatio=%.3f textRatio=%.3f inscribed=%v)",
			res.Kind, res.BgRatio, res.TextRatio, res.InscribedRect)
	}
	if res.BgHex != "#ffffff" {
		t.Fatalf("expected #ffffff background, got %s", res.BgHex)
	}
	if res.FgHex != "#111111" {
		t.Fatalf("expected crisp #111111 fg snap, got %s", res.FgHex)
	}
	if res.FgColor.R > 45 || res.FgColor.G > 45 || res.FgColor.B > 45 {
		t.Fatalf("expected dark fg color, got %s", res.FgHex)
	}

	// Verify all text stroke centers are captured in TextMask and 0 border pixels are erased.
	rw := res.ROI.Dx()
	for _, sr := range strokeRects {
		mx := (sr.Min.X + sr.Max.X) / 2
		my := (sr.Min.Y + sr.Max.Y) / 2
		idx := (my-res.ROI.Min.Y)*rw + (mx - res.ROI.Min.X)
		if !res.TextMask[idx] {
			t.Fatalf("expected text stroke point (%d,%d) in TextMask", mx, my)
		}
	}
	for _, bp := range borderPts {
		if bp.In(res.ROI) {
			idx := (bp.Y-res.ROI.Min.Y)*rw + (bp.X - res.ROI.Min.X)
			if res.TextMask[idx] {
				t.Fatalf("bubble border pixel (%d,%d) was wrongly marked inside TextMask", bp.X, bp.Y)
			}
		}
	}

	// Verify InscribedRect corners stay strictly inside the oval.
	corners := []image.Point{
		{X: res.InscribedRect.Min.X, Y: res.InscribedRect.Min.Y},
		{X: res.InscribedRect.Max.X - 1, Y: res.InscribedRect.Min.Y},
		{X: res.InscribedRect.Min.X, Y: res.InscribedRect.Max.Y - 1},
		{X: res.InscribedRect.Max.X - 1, Y: res.InscribedRect.Max.Y - 1},
	}
	for _, pt := range corners {
		dx := (float64(pt.X) - cx) / rx
		dy := (float64(pt.Y) - cy) / ry
		if dx*dx+dy*dy > 0.92 {
			t.Fatalf("inscribed corner %v escaped oval interior: rect=%v", pt, res.InscribedRect)
		}
	}

	if !res.InscribedRect.In(res.PlacementRect) || !res.PlacementRect.In(res.CleanRect) {
		t.Fatalf("expected InscribedRect %v <= PlacementRect %v <= CleanRect %v",
			res.InscribedRect, res.PlacementRect, res.CleanRect)
	}
}

func TestAnalyzeBubbleRegionInvertedBlackBubble(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 220, 220))
	drawFilledRect(img, img.Bounds(), color.NRGBA{R: 230, G: 230, B: 230, A: 255})

	cx, cy := 110.0, 110.0
	rx, ry := 65.0, 75.0
	for y := 20; y < 200; y++ {
		for x := 30; x < 190; x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			d := dx*dx + dy*dy
			if d <= 0.90 {
				img.SetNRGBA(x, y, color.NRGBA{R: 16, G: 16, B: 16, A: 255})
			} else if d <= 1.05 {
				img.SetNRGBA(x, y, color.NRGBA{R: 245, G: 245, B: 245, A: 255})
			}
		}
	}

	drawFilledRect(img, image.Rect(85, 65, 98, 150), color.NRGBA{R: 245, G: 245, B: 245, A: 255})
	drawFilledRect(img, image.Rect(118, 70, 130, 148), color.NRGBA{R: 245, G: 245, B: 245, A: 255})

	res := AnalyzeBubbleRegion(img, image.Rect(38, 28, 182, 192))
	if res.Kind != BubbleKindSolid {
		t.Fatalf("expected solid black bubble, got %s", res.Kind)
	}
	if res.BgColor.R > 30 || res.BgColor.G > 30 || res.BgColor.B > 30 {
		t.Fatalf("expected dark bg color, got %s", res.BgHex)
	}
	if res.FgColor.R < 220 || res.FgColor.G < 220 || res.FgColor.B < 220 {
		t.Fatalf("expected bright fg color, got %s", res.FgHex)
	}
}

func TestAnalyzeBubbleRegionSpikyShoutBubble(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 240, 240))
	drawFilledRect(img, img.Bounds(), color.NRGBA{R: 60, G: 60, B: 60, A: 255})

	cx, cy := 120.0, 120.0
	for y := 20; y < 220; y++ {
		for x := 20; x < 220; x++ {
			dx := float64(x) - cx
			dy := float64(y) - cy
			r := math.Hypot(dx, dy)
			ang := math.Atan2(dy, dx)
			spikeR := 68.0 + 22.0*math.Cos(ang*10.0)
			if r <= spikeR-3 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else if r <= spikeR {
				img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 15, B: 15, A: 255})
			}
		}
	}

	drawFilledRect(img, image.Rect(102, 85, 114, 155), color.NRGBA{R: 15, G: 15, B: 15, A: 255})
	drawFilledRect(img, image.Rect(126, 85, 138, 155), color.NRGBA{R: 15, G: 15, B: 15, A: 255})

	res := AnalyzeBubbleRegion(img, image.Rect(30, 30, 210, 210))
	if res.Kind != BubbleKindSolid {
		t.Fatalf("expected solid spiky bubble, got %s", res.Kind)
	}
	// Corners of InscribedRect must remain inside the inner spike radius.
	corners := []image.Point{
		{X: res.InscribedRect.Min.X, Y: res.InscribedRect.Min.Y},
		{X: res.InscribedRect.Max.X - 1, Y: res.InscribedRect.Min.Y},
		{X: res.InscribedRect.Min.X, Y: res.InscribedRect.Max.Y - 1},
		{X: res.InscribedRect.Max.X - 1, Y: res.InscribedRect.Max.Y - 1},
	}
	for _, pt := range corners {
		dx := float64(pt.X) - cx
		dy := float64(pt.Y) - cy
		ang := math.Atan2(dy, dx)
		spikeR := 68.0 + 22.0*math.Cos(ang*10.0)
		if math.Hypot(dx, dy) > spikeR-2 {
			t.Fatalf("inscribed corner %v outside spike interior (rect=%v)", pt, res.InscribedRect)
		}
	}
}

func TestAnalyzeBubbleRegionComplexScreentoneFallback(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 180, 180))
	for y := 0; y < 180; y++ {
		for x := 0; x < 180; x++ {
			c := color.NRGBA{R: 225, G: 225, B: 225, A: 255}
			if (x/2+y/2)%2 == 0 {
				c = color.NRGBA{R: 85, G: 85, B: 85, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	drawFilledRect(img, image.Rect(70, 50, 82, 130), color.NRGBA{R: 10, G: 10, B: 10, A: 255})
	drawFilledRect(img, image.Rect(96, 50, 108, 130), color.NRGBA{R: 10, G: 10, B: 10, A: 255})

	raw := image.Rect(30, 30, 150, 150)
	res := AnalyzeBubbleRegion(img, raw)
	if res.Kind != BubbleKindComplex {
		t.Fatalf("expected complex_bg on dense screentone, got %s (bgRatio=%.3f)", res.Kind, res.BgRatio)
	}
	if res.InscribedRect != raw {
		t.Fatalf("expected fallback InscribedRect=%v, got %v", raw, res.InscribedRect)
	}
}

func TestAnalyzeBubbleRegionTextDirection(t *testing.T) {
	// Case 1: 3 vertical columns with clear X gutters
	vImg := image.NewNRGBA(image.Rect(0, 0, 200, 200))
	drawFilledRect(vImg, vImg.Bounds(), color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	drawRectOutline(vImg, image.Rect(16, 16, 184, 184), color.NRGBA{R: 10, G: 10, B: 10, A: 255}, 4)
	for _, x := range []int{56, 94, 132} {
		for row := 0; row < 5; row++ {
			y := 40 + row*24
			drawFilledRect(vImg, image.Rect(x, y, x+14, y+18), color.NRGBA{R: 15, G: 15, B: 15, A: 255})
		}
	}
	vRes := AnalyzeBubbleRegion(vImg, image.Rect(24, 24, 176, 176))
	if vRes.TextDirection != TextDirVertical {
		t.Fatalf("expected vertical text direction, got %s", vRes.TextDirection)
	}

	// Case 2: 3 horizontal rows with clear Y gutters
	hImg := image.NewNRGBA(image.Rect(0, 0, 200, 200))
	drawFilledRect(hImg, hImg.Bounds(), color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	drawRectOutline(hImg, image.Rect(16, 16, 184, 184), color.NRGBA{R: 10, G: 10, B: 10, A: 255}, 4)
	for _, y := range []int{52, 92, 132} {
		for col := 0; col < 5; col++ {
			x := 40 + col*24
			drawFilledRect(hImg, image.Rect(x, y, x+18, y+14), color.NRGBA{R: 15, G: 15, B: 15, A: 255})
		}
	}
	hRes := AnalyzeBubbleRegion(hImg, image.Rect(24, 24, 176, 176))
	if hRes.TextDirection != TextDirHorizontal {
		t.Fatalf("expected horizontal text direction, got %s", hRes.TextDirection)
	}
}

func TestEncodeTextMaskPNGDataURL(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 160, 160))
	drawFilledRect(img, img.Bounds(), color.NRGBA{R: 50, G: 50, B: 50, A: 255})
	cx, cy, rx, ry := 80.0, 80.0, 50.0, 60.0
	for y := 15; y < 145; y++ {
		for x := 25; x < 135; x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			d := dx*dx + dy*dy
			if d <= 0.90 {
				img.SetNRGBA(x, y, color.NRGBA{R: 252, G: 252, B: 252, A: 255})
			} else if d <= 1.05 {
				img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 15, B: 15, A: 255})
			}
		}
	}
	drawFilledRect(img, image.Rect(74, 48, 86, 112), color.NRGBA{R: 15, G: 15, B: 15, A: 255})

	res := AnalyzeBubbleRegion(img, image.Rect(34, 24, 126, 136))
	if res.Kind != BubbleKindSolid {
		t.Fatalf("expected solid_bubble, got %s", res.Kind)
	}
	dataURL := EncodeTextMaskPNGDataURL(res)
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		t.Fatalf("expected PNG data URL prefix, got %q", dataURL)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		t.Fatalf("decode base64 mask: %v", err)
	}
	maskImg, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode PNG mask: %v", err)
	}
	if maskImg.Bounds().Dx() != res.ROI.Dx() || maskImg.Bounds().Dy() != res.ROI.Dy() {
		t.Fatalf("mask bounds %v mismatch ROI size %dx%d", maskImg.Bounds(), res.ROI.Dx(), res.ROI.Dy())
	}

	// Exterior corner pixel must remain transparent; interior glyph center must match BgColor.
	_, _, _, cornerA := maskImg.At(0, 0).RGBA()
	if cornerA != 0 {
		t.Fatalf("expected transparent mask corner, got alpha=%d", cornerA)
	}
	centerPx := color.NRGBAModel.Convert(maskImg.At(80-res.ROI.Min.X, 80-res.ROI.Min.Y)).(color.NRGBA)
	if centerPx.A != 255 || colorDelta(centerPx, res.BgColor) > 2 {
		t.Fatalf("expected opaque mask fill %v at glyph center, got %v", res.BgColor, centerPx)
	}
}

func TestAnalyzeBubbleRegionExpandsPartialClosedBubble(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 260, 260))
	drawFilledRect(img, img.Bounds(), color.NRGBA{R: 75, G: 75, B: 75, A: 255})

	// Draw a single closed oval white bubble spanning x=70..190, y=50..210.
	cx, cy, rx, ry := 130.0, 130.0, 60.0, 80.0
	for y := 40; y < 220; y++ {
		for x := 60; x < 200; x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			d := dx*dx + dy*dy
			if d <= 0.90 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else if d <= 1.04 {
				img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 15, B: 15, A: 255})
			}
		}
	}

	// Left text column (inside VLM partial box) and right text column (outside partial box).
	leftCol := image.Rect(96, 85, 110, 175)
	rightCol := image.Rect(148, 85, 162, 175)
	drawFilledRect(img, leftCol, color.NRGBA{R: 15, G: 15, B: 15, A: 255})
	drawFilledRect(img, rightCol, color.NRGBA{R: 15, G: 15, B: 15, A: 255})

	// Feed a narrow partial VLM rect covering only the left half of the closed bubble.
	partialRaw := image.Rect(78, 60, 132, 200)
	expanded := AnalyzeBubbleRegionWithPeers(img, partialRaw, nil)
	if expanded.Kind != BubbleKindSolid {
		t.Fatalf("expected solid bubble after closed-bubble expansion, got %s", expanded.Kind)
	}
	if expanded.PlacementRect.Max.X <= 155 {
		t.Fatalf("expected PlacementRect to expand rightward across bubble interior, got %v", expanded.PlacementRect)
	}
	rw := expanded.ROI.Dx()
	rxMid := (rightCol.Min.X + rightCol.Max.X) / 2
	ryMid := (rightCol.Min.Y + rightCol.Max.Y) / 2
	if !image.Pt(rxMid, ryMid).In(expanded.ROI) ||
		!expanded.TextMask[(ryMid-expanded.ROI.Min.Y)*rw+(rxMid-expanded.ROI.Min.X)] {
		t.Fatalf("expected expanded TextMask to cover right text column %v (ROI=%v)", rightCol, expanded.ROI)
	}

	// When a peer bubble rect occupies the right half, guard must block expanding into the peer.
	peerRight := image.Rect(136, 60, 184, 200)
	guarded := AnalyzeBubbleRegionWithPeers(img, partialRaw, []image.Rectangle{peerRight})
	if guarded.PlacementRect.Max.X > 140 {
		t.Fatalf("expected peer guard to block expansion into %v, got PlacementRect=%v", peerRight, guarded.PlacementRect)
	}
}

func TestAnalyzeBubbleRegionCleanWhitePreservesPureWhiteWithGrayFringe(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 180, 180))
	drawFilledRect(img, img.Bounds(), color.NRGBA{R: 40, G: 40, B: 40, A: 255})
	// Closed pure-white #ffffff bubble
	drawFilledRect(img, image.Rect(24, 24, 156, 156), color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	drawRectOutline(img, image.Rect(20, 20, 160, 160), color.NRGBA{R: 15, G: 15, B: 15, A: 255}, 4)

	// Draw dark text columns surrounded by 2px #e4e4e4 (bin 14) anti-aliasing fringes.
	drawFilledRect(img, image.Rect(68, 60, 84, 120), color.NRGBA{R: 228, G: 228, B: 228, A: 255})
	drawFilledRect(img, image.Rect(96, 60, 112, 120), color.NRGBA{R: 228, G: 228, B: 228, A: 255})
	drawFilledRect(img, image.Rect(70, 62, 82, 118), color.NRGBA{R: 20, G: 20, B: 20, A: 255})
	drawFilledRect(img, image.Rect(98, 62, 110, 118), color.NRGBA{R: 20, G: 20, B: 20, A: 255})

	res := AnalyzeBubbleRegion(img, image.Rect(28, 28, 152, 152))
	if res.Kind != BubbleKindSolid {
		t.Fatalf("expected solid_bubble, got %s", res.Kind)
	}
	if res.BgHex != "#ffffff" {
		t.Fatalf("expected pure #ffffff bg without gray fringe pull, got %s", res.BgHex)
	}
}

func TestResolveBubbleOverlapsHorizontalRow(t *testing.T) {
	bubbles := []TranslatedBubble{
		{X: 0.04, Y: 0.12, Width: 0.15, Height: 0.45, Translation: "네.. 네!"},
		{X: 0.17, Y: 0.14, Width: 0.16, Height: 0.45, Translation: "이로하부터!"},
		{X: 0.31, Y: 0.13, Width: 0.15, Height: 0.45, Translation: "그럼 우선"},
		{X: 0.44, Y: 0.15, Width: 0.18, Height: 0.45, Translation: "한 명씩"},
		// Nested duplicate inside #1 should be ignored rather than shrinking both.
		{X: 0.175, Y: 0.15, Width: 0.15, Height: 0.43, Translation: "중복"},
	}

	ResolveBubbleOverlaps(bubbles)

	for i := 0; i < 3; i++ {
		leftEnd := bubbles[i].X + bubbles[i].Width
		rightStart := bubbles[i+1].X
		if leftEnd > rightStart+1e-6 {
			t.Fatalf("bubble %d (%+v) still overlaps bubble %d (%+v)", i, bubbles[i], i+1, bubbles[i+1])
		}
	}
	for i, b := range bubbles {
		if b.Width < minResolvedBubbleDim-1e-6 || b.Height < minResolvedBubbleDim-1e-6 {
			t.Fatalf("bubble %d shrunk below min dimension: %+v", i, b)
		}
	}
	// Nested duplicate (#4) was mostly overlapped (>=85% of smaller area), so its Height stays untouched.
	if bubbles[4].Height != 0.43 {
		t.Fatalf("expected nested duplicate height preserved, got %f", bubbles[4].Height)
	}
}

func TestResolveBubbleOverlapsVerticalStack(t *testing.T) {
	bubbles := []TranslatedBubble{
		{X: 0.20, Y: 0.10, Width: 0.30, Height: 0.22, Translation: "위"},
		{X: 0.21, Y: 0.29, Width: 0.29, Height: 0.22, Translation: "아래"},
	}

	ResolveBubbleOverlaps(bubbles)

	if bubbles[0].Y+bubbles[0].Height > bubbles[1].Y+1e-6 {
		t.Fatalf("expected vertical overlap resolved: top=%+v bottom=%+v", bubbles[0], bubbles[1])
	}
	if bubbles[0].Width != 0.30 || bubbles[1].Width != 0.29 {
		t.Fatalf("expected X widths preserved during vertical split: %+v", bubbles)
	}
}

func renderComparisonSheet(src image.Image, results []BubbleSegmentResult) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	gap := 12
	canvas := image.NewNRGBA(image.Rect(0, 0, w*3+gap*2, h))
	drawFilledRect(canvas, canvas.Bounds(), color.NRGBA{R: 22, G: 22, B: 26, A: 255})

	panel1 := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(panel1, panel1.Bounds(), src, b.Min, draw.Src)

	panel2 := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(panel2, panel2.Bounds(), src, b.Min, draw.Src)

	panel3 := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(panel3, panel3.Bounds(), src, b.Min, draw.Src)

	for _, r := range results {
		rawLocal := r.RawRect.Sub(b.Min)
		inscrLocal := r.InscribedRect.Sub(b.Min)
		roiLocal := r.ROI.Sub(b.Min)
		rw := r.ROI.Dx()

		// Panel 1: masks & rects over original
		for y := roiLocal.Min.Y; y < roiLocal.Max.Y; y++ {
			ly := y - roiLocal.Min.Y
			for x := roiLocal.Min.X; x < roiLocal.Max.X; x++ {
				lx := x - roiLocal.Min.X
				idx := ly*rw + lx
				if r.TextMask != nil && r.TextMask[idx] {
					blendPixel(panel1, x, y, color.NRGBA{R: 255, G: 40, B: 210, A: 255}, 0.55)
				} else if r.BubbleMask != nil && r.BubbleMask[idx] {
					blendPixel(panel1, x, y, color.NRGBA{R: 0, G: 215, B: 255, A: 255}, 0.25)
				}
			}
		}
		drawRectOutline(panel1, rawLocal, color.NRGBA{R: 235, G: 55, B: 55, A: 255}, 2)
		drawRectOutline(panel1, inscrLocal, color.NRGBA{R: 35, G: 210, B: 90, A: 255}, 2)

		// Panel 2: old rectangle-cover simulation
		drawFilledRect(panel2, rawLocal, r.BgColor)

		// Panel 3: new text-mask erase + thin green inscribed rect guide
		localRes := r
		localRes.ROI = roiLocal
		localRes.RawRect = rawLocal
		localRes.InscribedRect = inscrLocal
		EraseBubbleText(panel3, localRes)
		drawRectOutline(panel3, inscrLocal, color.NRGBA{R: 35, G: 205, B: 85, A: 255}, 1)
	}

	draw.Draw(canvas, image.Rect(0, 0, w, h), panel1, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect(w+gap, 0, w*2+gap, h), panel2, image.Point{}, draw.Src)
	draw.Draw(canvas, image.Rect((w+gap)*2, 0, w*3+gap*2, h), panel3, image.Point{}, draw.Src)
	return canvas
}

func TestBubbleSegmentRealPages(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("KOMIKA_VISUAL_TEST_OUT"))
	if outDir == "" {
		t.Skip("set KOMIKA_VISUAL_TEST_OUT to run live VLM visual bubble segmentation test")
	}

	cfg := TranslationSettings{
		Enabled:       true,
		Endpoint:      "http://macstudio:1234/v1",
		Model:         "qwen4-35b-a3b-uncensored",
		ReasoningMode: "none",
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	fixtures := []string{
		filepath.Join("testdata", "K1466567_g2_144301.jpg"),
		filepath.Join("testdata", "K1466567_g5_144301.jpg"),
	}

	for _, relPath := range fixtures {
		f, err := os.Open(relPath)
		if err != nil {
			t.Fatalf("open %s: %v", relPath, err)
		}
		img, _, err := image.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", relPath, err)
		}

		jpegBytes, crop, origBounds, err := prepareTranslationImage(img)
		if err != nil {
			t.Fatalf("prepare %s: %v", relPath, err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		rawItems, err := runWithParseRetry(ctx, translationParseRetryCount, func() ([]rawVLMBubble, error) {
			rawOCR, callErr := callDetectionOCRVLM(ctx, client, cfg, jpegBytes)
			if callErr != nil {
				return nil, callErr
			}
			parsed, parseErr := parseRawBubbleList(rawOCR)
			if parseErr != nil {
				return nil, translationParseError{err: parseErr}
			}
			return parsed, nil
		})
		cancel()
		if err != nil {
			t.Fatalf("VLM OCR failed for %s: %v", relPath, err)
		}

		cropW := float64(crop.Dx())
		cropH := float64(crop.Dy())
		var xyxyRects, yxyxRects []image.Rectangle
		var sources []string
		for _, it := range rawItems {
			coords := it.BBox2D
			if len(coords) != 4 {
				coords = it.BBox
			}
			if len(coords) != 4 {
				continue
			}
			srcText := strings.TrimSpace(it.Source)
			if srcText == "" {
				srcText = strings.TrimSpace(it.TextContent)
			}
			if srcText == "" {
				continue
			}

			a0, a1, a2, a3 := coords[0], coords[1], coords[2], coords[3]
			makeRect := func(x1, y1, x2, y2 float64) image.Rectangle {
				if x1 > x2 {
					x1, x2 = x2, x1
				}
				if y1 > y2 {
					y1, y2 = y2, y1
				}
				px1 := int(math.Floor(float64(crop.Min.X) + (x1/1000.0)*cropW))
				py1 := int(math.Floor(float64(crop.Min.Y) + (y1/1000.0)*cropH))
				px2 := int(math.Ceil(float64(crop.Min.X) + (x2/1000.0)*cropW))
				py2 := int(math.Ceil(float64(crop.Min.Y) + (y2/1000.0)*cropH))
				return image.Rect(px1, py1, px2, py2).Intersect(origBounds)
			}
			xyxyRects = append(xyxyRects, makeRect(a0, a1, a2, a3))
			yxyxRects = append(yxyxRects, makeRect(a1, a0, a3, a2))
			sources = append(sources, srcText)
		}
		if len(sources) == 0 {
			t.Fatalf("expected non-zero bubbles for %s", relPath)
		}

		tStart := time.Now()
		useYXYX, xyxyScore, yxyxScore, _ := SelectBestBBoxOrder(img, xyxyRects, yxyxRects)
		chosenRects := xyxyRects
		if useYXYX {
			chosenRects = yxyxRects
		}
		results := make([]BubbleSegmentResult, len(chosenRects))
		peers := make([]image.Rectangle, 0, max(0, len(chosenRects)-1))
		for i, r := range chosenRects {
			peers = peers[:0]
			for j, pr := range chosenRects {
				if j != i {
					peers = append(peers, pr)
				}
			}
			results[i] = AnalyzeBubbleRegionWithPeers(img, r, peers)
		}
		totalMs := float64(time.Since(tStart).Microseconds()) / 1000.0
		orderLabel := "xyxy"
		if useYXYX {
			orderLabel = "yxyx"
		}
		t.Logf("[%s] orientation=%s (xyxyScore=%.3f vs yxyxScore=%.3f), %d bubbles in %.2fms total (%.2fms/bubble)",
			filepath.Base(relPath), orderLabel, xyxyScore, yxyxScore, len(results), totalMs, totalMs/float64(len(results)))

		for i, seg := range results {
			t.Logf("[%s #%d] kind=%s dir=%s bg=%s fg=%s bgRatio=%.3f textRatio=%.3f leak=%.3f conf=%.3f raw=%v clean=%v place=%v text=%v src=%q",
				filepath.Base(relPath), i, seg.Kind, seg.TextDirection,
				seg.BgHex, seg.FgHex, seg.BgRatio, seg.TextRatio, seg.BorderLeakRatio,
				seg.Confidence, seg.RawRect, seg.CleanRect, seg.PlacementRect, seg.TextRect, sources[i])
		}

		sheet := renderComparisonSheet(img, results)
		base := strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
		outPath := filepath.Join(outDir, "bubble_test_"+base+".png")
		outFile, err := os.Create(outPath)
		if err != nil {
			t.Fatalf("create output PNG %s: %v", outPath, err)
		}
		if err := png.Encode(outFile, sheet); err != nil {
			_ = outFile.Close()
			t.Fatalf("encode PNG %s: %v", outPath, err)
		}
		_ = outFile.Close()
		t.Logf("wrote visual comparison: %s", outPath)
	}
}
