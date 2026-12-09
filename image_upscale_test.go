package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"net/http"
	"path/filepath"
	"testing"
)

func TestGetUpscaledStreamRendersAndReleasesTile(t *testing.T) {
	svc := testService(t)
	comic, err := svc.openPath(filepath.Join("testdata", "reader-fixture"), false)
	if err != nil {
		t.Fatal(err)
	}
	if comic.PageCount < 1 {
		t.Fatal("fixture has no pages")
	}

	stream, err := svc.GetUpscaledStream(UpscaleRequest{
		PageIndex:    0,
		Rendering:    "highQuality",
		SourceX:      0,
		SourceY:      0,
		SourceWidth:  1,
		SourceHeight: 1,
		DestWidth:    8,
		DestHeight:   6,
	})
	if err != nil {
		t.Fatal(err)
	}
	if stream.Mime != "image/png" || stream.Token == "" || stream.URL == "" {
		t.Fatalf("stream=%+v", stream)
	}

	rr := serveMediaRequest(svc, http.MethodGet, stream.URL, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", rr.Code, rr.Body.String())
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(rr.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if format != "png" || config.Width != 8 || config.Height != 6 {
		t.Fatalf("format=%q size=%dx%d", format, config.Width, config.Height)
	}

	if err := svc.ReleasePageStream(stream.Token); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.archiveTempBytes != 0 || len(svc.streams) != 0 {
		t.Fatalf("temp=%d streams=%d", svc.archiveTempBytes, len(svc.streams))
	}
	if got := len(svc.upscaleDecoded); got != 1 {
		t.Fatalf("decoded upscale cache entries = %d, want 1", got)
	}
	if svc.upscaleDecodedBytes <= 0 {
		t.Fatal("decoded upscale cache byte accounting was not retained")
	}
}

func TestGetUpscaledStreamValidatesRequest(t *testing.T) {
	svc := testService(t)
	if _, err := svc.openPath(filepath.Join("testdata", "reader-fixture"), false); err != nil {
		t.Fatal(err)
	}

	base := UpscaleRequest{
		PageIndex:    0,
		Rendering:    "highQuality",
		SourceWidth:  1,
		SourceHeight: 1,
		DestWidth:    8,
		DestHeight:   8,
	}
	badRendering := base
	badRendering.Rendering = "xbrz"
	if _, err := svc.GetUpscaledStream(badRendering); !errors.Is(err, errUpscaleUnsupported) {
		t.Fatalf("rendering error=%v", err)
	}
	badSize := base
	badSize.DestWidth = maxUpscaleDestSide + 1
	if _, err := svc.GetUpscaledStream(badSize); !errors.Is(err, errUpscaleBounds) {
		t.Fatalf("size error=%v", err)
	}
	badPage := base
	badPage.PageIndex = 999
	if _, err := svc.GetUpscaledStream(badPage); !errors.Is(err, errPageOutOfRange) {
		t.Fatalf("page error=%v", err)
	}
}

func TestUpscaleDecodeCacheInvalidatesOnSourceSwitch(t *testing.T) {
	svc := testService(t)
	fixture := filepath.Join("testdata", "reader-fixture")
	if _, err := svc.openPath(fixture, false); err != nil {
		t.Fatal(err)
	}
	stream, err := svc.GetUpscaledStream(UpscaleRequest{
		PageIndex: 0, Rendering: "highQuality",
		SourceWidth: 1, SourceHeight: 1, DestWidth: 2, DestHeight: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleasePageStream(stream.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(fixture, false); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if len(svc.upscaleDecoded) != 0 || svc.upscaleDecodedBytes != 0 {
		t.Fatalf("cache survived source switch: entries=%d bytes=%d", len(svc.upscaleDecoded), svc.upscaleDecodedBytes)
	}
}

func TestNormalizeWebPYCbCrStudioRange(t *testing.T) {
	ycbcr := image.NewYCbCr(image.Rect(0, 0, 4, 4), image.YCbCrSubsampleRatio420)
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			yi := ycbcr.YOffset(x, y)
			ci := ycbcr.COffset(x, y)
			if x < 2 {
				// Studio white (Y=235, Cb=128, Cr=128)
				ycbcr.Y[yi] = 235
			} else {
				// Studio black (Y=16, Cb=128, Cr=128)
				ycbcr.Y[yi] = 16
			}
			ycbcr.Cb[ci] = 128
			ycbcr.Cr[ci] = 128
		}
	}

	norm := normalizeWebPYCbCr(ycbcr)
	whitePx := color.NRGBAModel.Convert(norm.At(0, 0)).(color.NRGBA)
	if whitePx != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("expected studio white Y=235 -> #ffffff, got %+v", whitePx)
	}
	blackPx := color.NRGBAModel.Convert(norm.At(2, 0)).(color.NRGBA)
	if blackPx != (color.NRGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Fatalf("expected studio black Y=16 -> #000000, got %+v", blackPx)
	}

	nycbcra := &image.NYCbCrA{
		YCbCr:   *ycbcr,
		A:       make([]uint8, len(ycbcr.Y)),
		AStride: ycbcr.YStride,
	}
	for i := range nycbcra.A {
		nycbcra.A[i] = 128
	}
	normAlpha := normalizeWebPYCbCr(nycbcra)
	alphaPx := color.NRGBAModel.Convert(normAlpha.At(0, 0)).(color.NRGBA)
	if alphaPx != (color.NRGBA{R: 255, G: 255, B: 255, A: 128}) {
		t.Fatalf("expected studio white with preserved alpha=128, got %+v", alphaPx)
	}

	rgba := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	if normalizeWebPYCbCr(rgba) != rgba {
		t.Fatalf("expected non-YCbCr image to be returned unchanged")
	}
}
