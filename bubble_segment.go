package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"sort"
)

// BubbleSegmentKind classifies whether a detected dialogue region sits inside a uniform-fill bubble or complex artwork.
type BubbleSegmentKind string

const (
	BubbleKindSolid   BubbleSegmentKind = "solid_bubble"
	BubbleKindComplex BubbleSegmentKind = "complex_bg"
)

// BubbleTextDirection indicates the primary reading orientation detected from interior glyph projections.
type BubbleTextDirection string

const (
	TextDirVertical   BubbleTextDirection = "vertical"
	TextDirHorizontal BubbleTextDirection = "horizontal"
	TextDirUnknown    BubbleTextDirection = "unknown"
)

// BubbleSegmentResult holds pixel-level speech-bubble segmentation, glyph masks, colors, and safe interior geometry.
type BubbleSegmentResult struct {
	Kind            BubbleSegmentKind
	TextDirection   BubbleTextDirection
	ROI             image.Rectangle
	RawRect         image.Rectangle
	CleanRect       image.Rectangle
	InscribedRect   image.Rectangle
	PlacementRect   image.Rectangle
	TextRect        image.Rectangle
	BgColor         color.NRGBA
	FgColor         color.NRGBA
	BgHex           string
	FgHex           string
	BubbleMask      []bool
	TextMask        []bool
	BgRatio         float64
	TextRatio       float64
	BorderLeakRatio float64
	Confidence      float64
}

// AnalyzeBubbleRegion segments a speech bubble and its enclosed text strokes inside rawRect using pure pixel analysis.
func AnalyzeBubbleRegion(img image.Image, rawRect image.Rectangle) BubbleSegmentResult {
	return AnalyzeBubbleRegionWithPeers(img, rawRect, nil)
}

// AnalyzeBubbleRegionWithPeers segments a speech bubble, allowing closed bubbles with partial VLM boxes to expand
// without encroaching on peer bounding boxes.
func AnalyzeBubbleRegionWithPeers(img image.Image, rawRect image.Rectangle, peerRects []image.Rectangle) BubbleSegmentResult {
	res := BubbleSegmentResult{
		Kind:          BubbleKindComplex,
		TextDirection: TextDirUnknown,
		BgColor:       color.NRGBA{R: 255, G: 255, B: 255, A: 255},
		FgColor:       color.NRGBA{R: 17, G: 17, B: 17, A: 255},
		BgHex:         "#ffffff",
		FgHex:         "#111111",
	}
	if img == nil {
		return res
	}
	bounds := img.Bounds()
	raw := rawRect.Intersect(bounds)
	res.RawRect = raw
	res.CleanRect = raw
	res.InscribedRect = raw
	res.PlacementRect = raw
	if raw.Empty() || raw.Dx() < 4 || raw.Dy() < 4 {
		return res
	}

	rawMinDim := min(raw.Dx(), raw.Dy())
	initPad := clampInt(rawMinDim/6, 6, 18)
	initROI := image.Rect(raw.Min.X-initPad, raw.Min.Y-initPad, raw.Max.X+initPad, raw.Max.Y+initPad).Intersect(bounds)
	if initROI.Empty() {
		return res
	}
	initPixels := extractROIPixels(img, initROI)
	bgColor := detectDominantBubbleBg(initPixels, initROI, raw)
	res.BgColor = bgColor
	res.BgHex = formatNRGBAHex(bgColor)

	workRect := raw
	widePad := clampInt(max(raw.Dx(), raw.Dy()), 28, 72)
	wideROI := image.Rect(raw.Min.X-widePad, raw.Min.Y-widePad, raw.Max.X+widePad, raw.Max.Y+widePad).Intersect(bounds)
	if !wideROI.Empty() {
		widePixels := extractROIPixels(img, wideROI)
		wideIsBg := make([]bool, len(widePixels))
		for i, px := range widePixels {
			wideIsBg[i] = isBubbleBgPixel(px, bgColor)
		}
		wideBgMask := extractCoreBubbleBgMask(wideIsBg, wideROI, raw)
		wideW, wideH := wideROI.Dx(), wideROI.Dy()
		wideLeak := computeBorderLeakRatio(wideBgMask, wideW, wideH)
		floodLocal := maskBoundingBoxInRect(wideBgMask, wideW, wideH, image.Rect(0, 0, wideW, wideH))
		floodRect := floodLocal.Add(wideROI.Min)
		if !floodRect.Empty() &&
			wideLeak <= 0.12 &&
			floodRect.Dx() <= raw.Dx()*2+raw.Dx()/2+24 &&
			floodRect.Dy() <= raw.Dy()*2+24 &&
			floodRect.Dx()*floodRect.Dy() > (raw.Dx()*raw.Dy()*108)/100 {
			encroachesPeer := false
			for _, peer := range peerRects {
				inter := floodRect.Intersect(peer)
				if !inter.Empty() && inter.Dx()*inter.Dy()*10 > peer.Dx()*peer.Dy() {
					encroachesPeer = true
					break
				}
			}
			if !encroachesPeer {
				workRect = floodRect
			}
		}
	}

	minDim := min(workRect.Dx(), workRect.Dy())
	pad := clampInt(minDim/6, 6, 18)
	roi := image.Rect(workRect.Min.X-pad, workRect.Min.Y-pad, workRect.Max.X+pad, workRect.Max.Y+pad).Intersect(bounds)
	res.ROI = roi
	rw, rh := roi.Dx(), roi.Dy()
	nPix := rw * rh
	if nPix == 0 {
		return res
	}

	pixels := extractROIPixels(img, roi)
	isBg := make([]bool, nPix)
	for i, px := range pixels {
		isBg[i] = isBubbleBgPixel(px, bgColor)
	}

	bubbleBgMask := extractCoreBubbleBgMask(isBg, roi, workRect)
	if refinedBg, ok := refineBubbleBgFromMask(pixels, bubbleBgMask, bgColor); ok {
		bgColor = refinedBg
		res.BgColor = refinedBg
		res.BgHex = formatNRGBAHex(refinedBg)
	}
	rawTextMask := extractEnclosedTextMask(bubbleBgMask, rw, rh)

	bubbleMask := make([]bool, nPix)
	for i := 0; i < nPix; i++ {
		bubbleMask[i] = bubbleBgMask[i] || rawTextMask[i]
	}

	dilateRadius := 2
	if minDim < 45 {
		dilateRadius = 1
	}
	textMask := dilateMaskClipped(rawTextMask, bubbleMask, rw, rh, dilateRadius)

	fgColor := detectBubbleFgColor(pixels, rawTextMask, bgColor)
	res.FgColor = fgColor
	res.FgHex = formatNRGBAHex(fgColor)
	res.BubbleMask = bubbleMask
	res.TextMask = textMask

	workInROI := workRect.Sub(roi.Min)
	cleanLocal := maskBoundingBoxInRect(bubbleMask, rw, rh, workInROI)
	if !cleanLocal.Empty() {
		res.CleanRect = cleanLocal.Add(roi.Min)
	}

	textLocal := maskBoundingBoxInRect(rawTextMask, rw, rh, image.Rect(0, 0, rw, rh))
	if !textLocal.Empty() {
		res.TextRect = textLocal.Add(roi.Min)
		res.TextDirection = detectTextDirection(rawTextMask, rw, textLocal)
	}

	erodeMargin := 2
	if minDim < 40 {
		erodeMargin = 1
	}
	inscribedSrc := buildInscribedSourceMask(bubbleMask, rw, rh, erodeMargin, workInROI)
	inscribedLocal := computeLargestInscribedRect(inscribedSrc, rw, rh, workInROI)

	workArea := float64(workRect.Dx() * workRect.Dy())
	workBgCount := countMaskInRect(bubbleMask, rw, workInROI)
	workTextCount := countMaskInRect(rawTextMask, rw, workInROI)
	res.BgRatio = float64(workBgCount) / workArea
	res.TextRatio = float64(workTextCount) / workArea
	res.BorderLeakRatio = computeBorderLeakRatio(bubbleBgMask, rw, rh)

	inscribedArea := float64(inscribedLocal.Dx() * inscribedLocal.Dy())
	solid := res.BgRatio >= 0.30 &&
		res.TextRatio >= 0.004 &&
		!inscribedLocal.Empty() &&
		inscribedLocal.Dx() >= 10 &&
		inscribedLocal.Dy() >= 10 &&
		(inscribedArea/workArea) >= 0.08

	if solid {
		res.Kind = BubbleKindSolid
		res.InscribedRect = inscribedLocal.Add(roi.Min)
		placement := res.InscribedRect
		if !res.TextRect.Empty() && !res.CleanRect.Empty() {
			textInBubble := res.TextRect.Intersect(res.CleanRect)
			if !textInBubble.Empty() {
				u := placement.Union(textInBubble).Intersect(res.CleanRect)
				if !u.Empty() {
					placement = u
				}
			}
		}
		res.PlacementRect = placement
	} else {
		res.Kind = BubbleKindComplex
		res.InscribedRect = raw
		res.PlacementRect = raw
	}

	inscribedRatio := inscribedArea / workArea
	if !solid {
		inscribedRatio = 0
	}
	conf := 0.55*minFloat(1.0, res.BgRatio/0.75) + 0.30*minFloat(1.0, inscribedRatio/0.65) + 0.15*(1.0-minFloat(1.0, res.BorderLeakRatio*0.5))
	if !solid {
		conf *= 0.45
	}
	res.Confidence = clamp01(conf)
	return res
}

// SelectBestBBoxOrder compares [x1,y1,x2,y2] vs [y1,x1,y2,x2] candidate rect sets using pixel segmentation
// so VLMs that emit [ymin,xmin,ymax,xmax] (e.g. Gemma) are detected and oriented accurately.
func SelectBestBBoxOrder(
	img image.Image,
	xyxyRects, yxyxRects []image.Rectangle,
) (useYXYX bool, xyxyScore, yxyxScore float64, chosen []BubbleSegmentResult) {
	scoreList := func(rects []image.Rectangle) (float64, int, []BubbleSegmentResult) {
		res := make([]BubbleSegmentResult, 0, len(rects))
		score := 0.0
		solidCount := 0
		for _, r := range rects {
			seg := AnalyzeBubbleRegion(img, r)
			res = append(res, seg)
			score += seg.Confidence
			if seg.Kind == BubbleKindSolid {
				solidCount++
				score += 0.5
			}
		}
		return score, solidCount, res
	}
	xyxyScore, xyxySolid, xyxyRes := scoreList(xyxyRects)
	yxyxScore, yxyxSolid, yxyxRes := scoreList(yxyxRects)
	if yxyxScore > xyxyScore+0.35 && yxyxSolid >= xyxySolid {
		return true, xyxyScore, yxyxScore, yxyxRes
	}
	return false, xyxyScore, yxyxScore, xyxyRes
}

// EncodeTextMaskPNGDataURL encodes only the segmented interior glyph mask pixels as a transparent-background PNG data URL.
func EncodeTextMaskPNGDataURL(res BubbleSegmentResult) string {
	if res.Kind != BubbleKindSolid || res.ROI.Empty() {
		return ""
	}
	rw, rh := res.ROI.Dx(), res.ROI.Dy()
	nPix := rw * rh
	if nPix == 0 || len(res.TextMask) != nPix {
		return ""
	}
	bg := res.BgColor
	bg.A = 255
	pal := image.NewPaletted(image.Rect(0, 0, rw, rh), color.Palette{
		color.NRGBA{R: 0, G: 0, B: 0, A: 0},
		bg,
	})
	hasMask := false
	for y := 0; y < rh; y++ {
		srcRow := y * rw
		dstRow := y * pal.Stride
		for x := 0; x < rw; x++ {
			if res.TextMask[srcRow+x] {
				pal.Pix[dstRow+x] = 1
				hasMask = true
			}
		}
	}
	if !hasMask {
		return ""
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, pal); err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

const (
	bubbleOverlapGap     = 0.005
	minResolvedBubbleDim = 0.028
)

// ResolveBubbleOverlaps separates overlapping adjacent speech-bubble rects in-place without merging or discarding entries.
func ResolveBubbleOverlaps(bubbles []TranslatedBubble) {
	if len(bubbles) < 2 {
		return
	}
	clampAxis := func(pos, size *float64) {
		if *size < minResolvedBubbleDim {
			*size = minResolvedBubbleDim
		}
		if *size > 1.0 {
			*size = 1.0
		}
		if *pos < 0 {
			*pos = 0
		}
		if *pos+*size > 1.0 {
			*pos = math.Max(0, 1.0-*size)
		}
	}

	const maxPasses = 3
	for pass := 0; pass < maxPasses; pass++ {
		changed := false
		for i := 0; i < len(bubbles); i++ {
			for j := i + 1; j < len(bubbles); j++ {
				a := &bubbles[i]
				b := &bubbles[j]
				ox := math.Min(a.X+a.Width, b.X+b.Width) - math.Max(a.X, b.X)
				oy := math.Min(a.Y+a.Height, b.Y+b.Height) - math.Max(a.Y, b.Y)
				if ox <= 0 || oy <= 0 {
					continue
				}
				minArea := math.Min(a.Width*a.Height, b.Width*b.Height)
				if minArea <= 0 || (ox*oy)/minArea >= 0.85 {
					continue
				}

				minW := math.Min(a.Width, b.Width)
				minH := math.Min(a.Height, b.Height)
				if minW <= 0 || minH <= 0 {
					continue
				}

				if ox/minW <= oy/minH {
					left, right := a, b
					if a.X+a.Width*0.5 > b.X+b.Width*0.5 {
						left, right = b, a
					}
					need := ox + bubbleOverlapGap
					slackL := math.Max(0, left.Width-minResolvedBubbleDim)
					slackR := math.Max(0, right.Width-minResolvedBubbleDim)
					maxTrim := slackL + slackR
					if maxTrim <= 1e-6 {
						continue
					}
					trimTotal := math.Min(need, maxTrim)
					trimL := math.Min(slackL, trimTotal*0.5)
					trimR := math.Min(slackR, trimTotal*0.5)
					rem := trimTotal - (trimL + trimR)
					if rem > 0 {
						addL := math.Min(slackL-trimL, rem)
						trimL += addL
						rem -= addL
					}
					if rem > 0 {
						addR := math.Min(slackR-trimR, rem)
						trimR += addR
					}
					if trimL+trimR <= 1e-6 {
						continue
					}
					left.Width -= trimL
					right.X += trimR
					right.Width -= trimR
					clampAxis(&left.X, &left.Width)
					clampAxis(&right.X, &right.Width)
					changed = true
				} else {
					top, bottom := a, b
					if a.Y+a.Height*0.5 > b.Y+b.Height*0.5 {
						top, bottom = b, a
					}
					need := oy + bubbleOverlapGap
					slackT := math.Max(0, top.Height-minResolvedBubbleDim)
					slackB := math.Max(0, bottom.Height-minResolvedBubbleDim)
					maxTrim := slackT + slackB
					if maxTrim <= 1e-6 {
						continue
					}
					trimTotal := math.Min(need, maxTrim)
					trimT := math.Min(slackT, trimTotal*0.5)
					trimB := math.Min(slackB, trimTotal*0.5)
					rem := trimTotal - (trimT + trimB)
					if rem > 0 {
						addT := math.Min(slackT-trimT, rem)
						trimT += addT
						rem -= addT
					}
					if rem > 0 {
						addB := math.Min(slackB-trimB, rem)
						trimB += addB
					}
					if trimT+trimB <= 1e-6 {
						continue
					}
					top.Height -= trimT
					bottom.Y += trimB
					bottom.Height -= trimB
					clampAxis(&top.Y, &top.Height)
					clampAxis(&bottom.Y, &bottom.Height)
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
}

// EraseBubbleText fills the detected text strokes (solid bubble) or fallback bbox (complex background) on dst.
func EraseBubbleText(dst *image.NRGBA, res BubbleSegmentResult) {
	if dst == nil || res.ROI.Empty() {
		return
	}
	bounds := dst.Bounds()
	if res.Kind == BubbleKindSolid && len(res.TextMask) == res.ROI.Dx()*res.ROI.Dy() {
		roi := res.ROI
		rw := roi.Dx()
		clipped := roi.Intersect(bounds)
		for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
			ly := y - roi.Min.Y
			rowOff := ly * rw
			for x := clipped.Min.X; x < clipped.Max.X; x++ {
				if res.TextMask[rowOff+(x-roi.Min.X)] {
					dst.SetNRGBA(x, y, res.BgColor)
				}
			}
		}
		return
	}

	clipped := res.RawRect.Intersect(bounds)
	for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
		for x := clipped.Min.X; x < clipped.Max.X; x++ {
			dst.SetNRGBA(x, y, res.BgColor)
		}
	}
}

func extractROIPixels(img image.Image, roi image.Rectangle) []color.NRGBA {
	rw, rh := roi.Dx(), roi.Dy()
	out := make([]color.NRGBA, rw*rh)
	idx := 0
	for y := roi.Min.Y; y < roi.Max.Y; y++ {
		for x := roi.Min.X; x < roi.Max.X; x++ {
			out[idx] = nrgbaAt(img, x, y)
			idx++
		}
	}
	return out
}

func detectDominantBubbleBg(pixels []color.NRGBA, roi, raw image.Rectangle) color.NRGBA {
	var bins [4096]int
	rw := roi.Dx()
	rawW, rawH := raw.Dx(), raw.Dy()
	// Elliptical / spiky bubbles leave outside artwork in bbox corners; weight the center 50% strongly.
	centerMinX := raw.Min.X + rawW/4
	centerMaxX := raw.Max.X - rawW/4
	centerMinY := raw.Min.Y + rawH/4
	centerMaxY := raw.Max.Y - rawH/4
	innerMinX := raw.Min.X + rawW/10
	innerMaxX := raw.Max.X - rawW/10
	innerMinY := raw.Min.Y + rawH/10
	innerMaxY := raw.Max.Y - rawH/10

	for y := raw.Min.Y; y < raw.Max.Y; y++ {
		ly := y - roi.Min.Y
		inCenterY := y >= centerMinY && y < centerMaxY
		inInnerY := y >= innerMinY && y < innerMaxY
		for x := raw.Min.X; x < raw.Max.X; x++ {
			px := pixels[ly*rw+(x-roi.Min.X)]
			bin := ((int(px.R) >> 4) << 8) | ((int(px.G) >> 4) << 4) | (int(px.B) >> 4)
			w := 1
			if inCenterY && x >= centerMinX && x < centerMaxX {
				w = 6
			} else if inInnerY && x >= innerMinX && x < innerMaxX {
				w = 2
			}
			bins[bin] += w
		}
	}

	peakBin := 0
	peakWeight := -1
	for i, w := range bins {
		if w > peakWeight {
			peakWeight = w
			peakBin = i
		}
	}
	pr := (peakBin >> 8) & 0xF
	pg := (peakBin >> 4) & 0xF
	pb := peakBin & 0xF

	// Prefer pixels strictly inside the dominant peak bin so anti-aliased edge gray doesn't pull clean whites darker.
	rs := make([]uint8, 0, rawW*rawH/2)
	gs := make([]uint8, 0, rawW*rawH/2)
	bs := make([]uint8, 0, rawW*rawH/2)
	for y := raw.Min.Y; y < raw.Max.Y; y++ {
		ly := y - roi.Min.Y
		for x := raw.Min.X; x < raw.Max.X; x++ {
			px := pixels[ly*rw+(x-roi.Min.X)]
			br := int(px.R) >> 4
			bg := int(px.G) >> 4
			bb := int(px.B) >> 4
			if br == pr && bg == pg && bb == pb {
				rs = append(rs, px.R)
				gs = append(gs, px.G)
				bs = append(bs, px.B)
			}
		}
	}
	minExact := max(32, (rawW*rawH)/12)
	if len(rs) < minExact {
		rs = rs[:0]
		gs = gs[:0]
		bs = bs[:0]
		for y := raw.Min.Y; y < raw.Max.Y; y++ {
			ly := y - roi.Min.Y
			for x := raw.Min.X; x < raw.Max.X; x++ {
				px := pixels[ly*rw+(x-roi.Min.X)]
				br := int(px.R) >> 4
				bg := int(px.G) >> 4
				bb := int(px.B) >> 4
				if absInt(br-pr) <= 1 && absInt(bg-pg) <= 1 && absInt(bb-pb) <= 1 {
					rs = append(rs, px.R)
					gs = append(gs, px.G)
					bs = append(bs, px.B)
				}
			}
		}
	}
	if len(rs) == 0 {
		return color.NRGBA{R: uint8(pr*16 + 8), G: uint8(pg*16 + 8), B: uint8(pb*16 + 8), A: 255}
	}
	return color.NRGBA{
		R: medianUint8(rs),
		G: medianUint8(gs),
		B: medianUint8(bs),
		A: 255,
	}
}

func refineBubbleBgFromMask(pixels []color.NRGBA, bgMask []bool, seed color.NRGBA) (color.NRGBA, bool) {
	pr := int(seed.R) >> 4
	pg := int(seed.G) >> 4
	pb := int(seed.B) >> 4
	rs := make([]uint8, 0, len(bgMask)/2)
	gs := make([]uint8, 0, len(bgMask)/2)
	bs := make([]uint8, 0, len(bgMask)/2)
	for i, inBg := range bgMask {
		if !inBg {
			continue
		}
		px := pixels[i]
		if (int(px.R)>>4) == pr && (int(px.G)>>4) == pg && (int(px.B)>>4) == pb {
			rs = append(rs, px.R)
			gs = append(gs, px.G)
			bs = append(bs, px.B)
		}
	}
	if len(rs) < 16 {
		return color.NRGBA{}, false
	}
	return color.NRGBA{
		R: medianUint8(rs),
		G: medianUint8(gs),
		B: medianUint8(bs),
		A: 255,
	}, true
}

func pixelLum(c color.NRGBA) float64 {
	return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
}

func isBubbleBgPixel(px, bg color.NRGBA) bool {
	if colorDelta(px, bg) > 38 {
		return false
	}
	return math.Abs(pixelLum(px)-pixelLum(bg)) <= 34
}

func extractCoreBubbleBgMask(isBg []bool, roi, raw image.Rectangle) []bool {
	rw, rh := roi.Dx(), roi.Dy()
	nPix := rw * rh
	out := make([]bool, nPix)

	core := raw
	if raw.Dx() >= 16 && raw.Dy() >= 16 {
		mx := raw.Dx() / 4
		my := raw.Dy() / 4
		core = image.Rect(raw.Min.X+mx, raw.Min.Y+my, raw.Max.X-mx, raw.Max.Y-my)
	}
	coreLocal := core.Sub(roi.Min)

	visited := make([]bool, nPix)
	queue := make([]int, 0, nPix/4)
	bestComp := make([]int, 0)
	bestScore := -1

	for ly := coreLocal.Min.Y; ly < coreLocal.Max.Y; ly++ {
		for lx := coreLocal.Min.X; lx < coreLocal.Max.X; lx++ {
			start := ly*rw + lx
			if !isBg[start] || visited[start] {
				continue
			}
			visited[start] = true
			queue = queue[:0]
			queue = append(queue, start)
			coreHits := 0
			for head := 0; head < len(queue); head++ {
				cur := queue[head]
				cy := cur / rw
				cx := cur % rw
				if cx >= coreLocal.Min.X && cx < coreLocal.Max.X && cy >= coreLocal.Min.Y && cy < coreLocal.Max.Y {
					coreHits++
				}
				if cx > 0 {
					n := cur - 1
					if isBg[n] && !visited[n] {
						visited[n] = true
						queue = append(queue, n)
					}
				}
				if cx+1 < rw {
					n := cur + 1
					if isBg[n] && !visited[n] {
						visited[n] = true
						queue = append(queue, n)
					}
				}
				if cy > 0 {
					n := cur - rw
					if isBg[n] && !visited[n] {
						visited[n] = true
						queue = append(queue, n)
					}
				}
				if cy+1 < rh {
					n := cur + rw
					if isBg[n] && !visited[n] {
						visited[n] = true
						queue = append(queue, n)
					}
				}
			}
			// Prefer the component dominating the bubble core rather than an exterior margin pocket.
			score := coreHits*4 + len(queue)
			if score > bestScore {
				bestScore = score
				bestComp = append(bestComp[:0], queue...)
			}
		}
	}

	for _, idx := range bestComp {
		out[idx] = true
	}
	return out
}

func extractEnclosedTextMask(bubbleBgMask []bool, rw, rh int) []bool {
	nPix := rw * rh
	exterior := make([]bool, nPix)
	queue := make([]int, 0, nPix/4)

	pushIfExterior := func(idx int) {
		if !bubbleBgMask[idx] && !exterior[idx] {
			exterior[idx] = true
			queue = append(queue, idx)
		}
	}

	for lx := 0; lx < rw; lx++ {
		pushIfExterior(lx)
		if rh > 1 {
			pushIfExterior((rh-1)*rw + lx)
		}
	}
	for ly := 1; ly < rh-1; ly++ {
		pushIfExterior(ly * rw)
		if rw > 1 {
			pushIfExterior(ly*rw + (rw - 1))
		}
	}

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		cy := cur / rw
		cx := cur % rw
		if cx > 0 {
			pushIfExterior(cur - 1)
		}
		if cx+1 < rw {
			pushIfExterior(cur + 1)
		}
		if cy > 0 {
			pushIfExterior(cur - rw)
		}
		if cy+1 < rh {
			pushIfExterior(cur + rw)
		}
	}

	rawText := make([]bool, nPix)
	for i := 0; i < nPix; i++ {
		if !bubbleBgMask[i] && !exterior[i] {
			rawText[i] = true
		}
	}
	return rawText
}

func dilateMaskClipped(src, clip []bool, rw, rh, radius int) []bool {
	nPix := rw * rh
	out := make([]bool, nPix)
	r2 := radius * radius
	for y := 0; y < rh; y++ {
		row := y * rw
		for x := 0; x < rw; x++ {
			if !src[row+x] {
				continue
			}
			y0 := max(0, y-radius)
			y1 := min(rh-1, y+radius)
			x0 := max(0, x-radius)
			x1 := min(rw-1, x+radius)
			for ny := y0; ny <= y1; ny++ {
				dy := ny - y
				dy2 := dy * dy
				nrow := ny * rw
				for nx := x0; nx <= x1; nx++ {
					dx := nx - x
					if dx*dx+dy2 <= r2 && clip[nrow+nx] {
						out[nrow+nx] = true
					}
				}
			}
		}
	}
	return out
}

func detectBubbleFgColor(pixels []color.NRGBA, rawTextMask []bool, bg color.NRGBA) color.NRGBA {
	type fgCand struct {
		c     color.NRGBA
		delta int
	}
	cands := make([]fgCand, 0, 256)
	for i, isText := range rawTextMask {
		if !isText {
			continue
		}
		px := pixels[i]
		cands = append(cands, fgCand{c: px, delta: colorDelta(px, bg)})
	}
	if len(cands) == 0 {
		if pixelLum(bg) >= 140 {
			return color.NRGBA{R: 17, G: 17, B: 17, A: 255}
		}
		return color.NRGBA{R: 247, G: 247, B: 247, A: 255}
	}

	sort.Slice(cands, func(i, j int) bool {
		return cands[i].delta > cands[j].delta
	})
	// Use the highest-contrast 20% of glyph pixels so anti-aliased thin strokes don't wash out to gray.
	top := max(1, len(cands)/5)
	rs := make([]uint8, top)
	gs := make([]uint8, top)
	bs := make([]uint8, top)
	for i := 0; i < top; i++ {
		rs[i] = cands[i].c.R
		gs[i] = cands[i].c.G
		bs[i] = cands[i].c.B
	}
	fg := color.NRGBA{
		R: medianUint8(rs),
		G: medianUint8(gs),
		B: medianUint8(bs),
		A: 255,
	}
	spread := int(max(fg.R, max(fg.G, fg.B))) - int(min(fg.R, min(fg.G, fg.B)))
	bgLum := pixelLum(bg)
	fgLum := pixelLum(fg)
	if spread < 25 {
		if bgLum >= 195 && fgLum < 105 {
			return color.NRGBA{R: 17, G: 17, B: 17, A: 255}
		}
		if bgLum <= 60 && fgLum > 155 {
			return color.NRGBA{R: 247, G: 247, B: 247, A: 255}
		}
	}
	return fg
}

func buildInscribedSourceMask(bubbleMask []bool, rw, rh, margin int, rawInROI image.Rectangle) []bool {
	out := make([]bool, rw*rh)
	for y := rawInROI.Min.Y; y < rawInROI.Max.Y; y++ {
		row := y * rw
		for x := rawInROI.Min.X; x < rawInROI.Max.X; x++ {
			if !bubbleMask[row+x] {
				continue
			}
			ok := true
			y0 := max(0, y-margin)
			y1 := min(rh-1, y+margin)
			x0 := max(0, x-margin)
			x1 := min(rw-1, x+margin)
			for ny := y0; ny <= y1 && ok; ny++ {
				nrow := ny * rw
				for nx := x0; nx <= x1; nx++ {
					if !bubbleMask[nrow+nx] {
						ok = false
						break
					}
				}
			}
			if ok {
				out[row+x] = true
			}
		}
	}
	return out
}

func computeLargestInscribedRect(mask []bool, rw, rh int, rawInROI image.Rectangle) image.Rectangle {
	boxW := rawInROI.Dx()
	boxH := rawInROI.Dy()
	if boxW <= 0 || boxH <= 0 {
		return image.Rectangle{}
	}
	minValidW := min(12, max(1, boxW/3))
	minValidH := min(12, max(1, boxH/3))

	heights := make([]int, boxW)
	stack := make([]int, 0, boxW+1)

	var bestSubstantial image.Rectangle
	bestSubstantialArea := 0
	var bestAny image.Rectangle
	bestAnyArea := 0

	for ly := rawInROI.Min.Y; ly < rawInROI.Max.Y; ly++ {
		rowOff := ly * rw
		for cx := 0; cx < boxW; cx++ {
			if mask[rowOff+(rawInROI.Min.X+cx)] {
				heights[cx]++
			} else {
				heights[cx] = 0
			}
		}

		stack = stack[:0]
		for cx := 0; cx <= boxW; cx++ {
			curH := 0
			if cx < boxW {
				curH = heights[cx]
			}
			for len(stack) > 0 && heights[stack[len(stack)-1]] > curH {
				topIdx := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				h := heights[topIdx]
				if h == 0 {
					continue
				}
				left := 0
				if len(stack) > 0 {
					left = stack[len(stack)-1] + 1
				}
				w := cx - left
				area := w * h
				cand := image.Rect(
					rawInROI.Min.X+left,
					ly-h+1,
					rawInROI.Min.X+cx,
					ly+1,
				)
				if area > bestAnyArea {
					bestAnyArea = area
					bestAny = cand
				}
				if w >= minValidW && h >= minValidH && area > bestSubstantialArea {
					bestSubstantialArea = area
					bestSubstantial = cand
				}
			}
			stack = append(stack, cx)
		}
	}

	if bestSubstantialArea > 0 {
		return bestSubstantial
	}
	return bestAny
}

func detectTextDirection(rawTextMask []bool, rw int, textLocal image.Rectangle) BubbleTextDirection {
	tw, th := textLocal.Dx(), textLocal.Dy()
	if tw < 4 || th < 4 {
		return TextDirUnknown
	}
	colProj := make([]int, tw)
	rowProj := make([]int, th)
	total := 0
	for y := 0; y < th; y++ {
		row := (textLocal.Min.Y + y) * rw
		for x := 0; x < tw; x++ {
			if rawTextMask[row+(textLocal.Min.X+x)] {
				colProj[x]++
				rowProj[y]++
				total++
			}
		}
	}
	if total == 0 {
		return TextDirUnknown
	}

	colGaps, colCV := projectionSeparation(colProj, max(1, th/25))
	rowGaps, rowCV := projectionSeparation(rowProj, max(1, tw/25))

	// Strong zero-gutter lanes along X vs Y directly indicate vertical columns vs horizontal rows.
	if colGaps > rowGaps+1 && colCV >= rowCV*0.95 {
		return TextDirVertical
	}
	if rowGaps > colGaps+1 && rowCV >= colCV*0.95 {
		return TextDirHorizontal
	}
	if colCV > rowCV*1.20 {
		return TextDirVertical
	}
	if rowCV > colCV*1.20 {
		return TextDirHorizontal
	}

	// Single-line tie-breaker using text bounding-box aspect ratio.
	if float64(th) >= float64(tw)*1.25 {
		return TextDirVertical
	}
	if float64(tw) >= float64(th)*1.25 {
		return TextDirHorizontal
	}
	return TextDirUnknown
}

func projectionSeparation(proj []int, minGutterRun int) (int, float64) {
	if len(proj) == 0 {
		return 0, 0
	}
	sum := 0
	for _, v := range proj {
		sum += v
	}
	mean := float64(sum) / float64(len(proj))
	if mean <= 0 {
		return 0, 0
	}
	var sq float64
	gaps := 0
	run := 0
	for _, v := range proj {
		d := float64(v) - mean
		sq += d * d
		if v == 0 {
			run++
		} else {
			if run >= minGutterRun {
				gaps++
			}
			run = 0
		}
	}
	if run >= minGutterRun {
		gaps++
	}
	cv := math.Sqrt(sq/float64(len(proj))) / mean
	return gaps, cv
}

func maskBoundingBoxInRect(mask []bool, rw, rh int, limit image.Rectangle) image.Rectangle {
	clipped := limit.Intersect(image.Rect(0, 0, rw, rh))
	if clipped.Empty() {
		return image.Rectangle{}
	}
	minX, minY := rw, rh
	maxX, maxY := -1, -1
	for y := clipped.Min.Y; y < clipped.Max.Y; y++ {
		row := y * rw
		for x := clipped.Min.X; x < clipped.Max.X; x++ {
			if mask[row+x] {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

func countMaskInRect(mask []bool, rw int, rect image.Rectangle) int {
	count := 0
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		row := y * rw
		for x := rect.Min.X; x < rect.Max.X; x++ {
			if mask[row+x] {
				count++
			}
		}
	}
	return count
}

func computeBorderLeakRatio(mask []bool, rw, rh int) float64 {
	if rw <= 0 || rh <= 0 {
		return 0
	}
	total := 0
	hits := 0
	for lx := 0; lx < rw; lx++ {
		total++
		if mask[lx] {
			hits++
		}
		if rh > 1 {
			total++
			if mask[(rh-1)*rw+lx] {
				hits++
			}
		}
	}
	for ly := 1; ly < rh-1; ly++ {
		total++
		if mask[ly*rw] {
			hits++
		}
		if rw > 1 {
			total++
			if mask[ly*rw+(rw-1)] {
				hits++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

func medianUint8(vals []uint8) uint8 {
	if len(vals) == 0 {
		return 0
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	return vals[len(vals)/2]
}

func formatNRGBAHex(c color.NRGBA) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
