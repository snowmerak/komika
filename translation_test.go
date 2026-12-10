package main

import (
	"archive/zip"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func makePaddedTestJPEG(t *testing.T, name string, panelShade uint8) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 600, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 600; x++ {
			c := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			if x >= 100 && x < 500 && y >= 50 && y < 550 {
				c = color.NRGBA{R: panelShade, G: panelShade, B: panelShade, A: 255}
				if x >= 150 && x < 260 && y >= 100 && y < 240 {
					c = color.NRGBA{R: 252, G: 252, B: 252, A: 255}
				}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	p := filepath.Join(t.TempDir(), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTranslationStoreDefaultsValidationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	store, err := NewTranslationStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := store.Get()
	if got.Enabled || got.AutoTranslate {
		t.Fatalf("expected translation Show and Auto disabled by default: %+v", got)
	}
	expectedDefaultDetectionModel := "qwen4-35b-a3b-uncensored"
	expectedDefaultTranslationModel := "gemma4-26b-a4b-qat-uncensored-hauhaucs-balanced-mtp"
	if got.Endpoint != defaultTranslationEndpoint ||
		got.Model != expectedDefaultDetectionModel ||
		got.TranslationModel != expectedDefaultTranslationModel ||
		got.ReasoningMode != "none" ||
		got.PrefetchAhead != defaultTranslationPrefetchAhead {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	if _, err := store.Update(TranslationSettings{
		Enabled:  true,
		Endpoint: "ftp://invalid.local/v1",
	}); err == nil {
		t.Fatalf("expected invalid scheme error")
	}

	if _, err := store.Update(TranslationSettings{
		Enabled:       true,
		Endpoint:      "http://macstudio:1234/v1/",
		ReasoningMode: "bogus",
	}); err == nil {
		t.Fatalf("expected invalid reasoningMode error")
	}

	if _, err := store.Update(TranslationSettings{
		Enabled:       true,
		Endpoint:      "http://macstudio:1234/v1",
		PrefetchAhead: -1,
	}); err == nil {
		t.Fatalf("expected negative prefetchAhead error")
	}
	if _, err := store.Update(TranslationSettings{
		Enabled:       true,
		Endpoint:      "http://macstudio:1234/v1",
		PrefetchAhead: 11,
	}); err == nil {
		t.Fatalf("expected oversized prefetchAhead error")
	}

	updated, err := store.Update(TranslationSettings{
		Enabled:          true,
		AutoTranslate:    false,
		Endpoint:         "http://127.0.0.1:8080/v1/",
		Model:            "ocr-vlm",
		TranslationModel: "translator-llm",
		APIKey:           "secret-key",
		TargetLanguage:   "English",
		ReasoningMode:    "default",
		PrefetchAhead:    0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Endpoint != "http://127.0.0.1:8080/v1" ||
		updated.PrefetchAhead != 0 ||
		!updated.Enabled ||
		updated.AutoTranslate ||
		updated.Model != "ocr-vlm" ||
		updated.TranslationModel != "translator-llm" {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	reloaded, err := NewTranslationStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Get() != updated {
		t.Fatalf("reloaded mismatch: got %+v want %+v", reloaded.Get(), updated)
	}

	// translationConfigKey must depend only on TargetLanguage (trimmed, case-insensitive), ignoring endpoint/model/reasoning changes.
	kEmpty := translationConfigKey(TranslationSettings{Endpoint: "http://x/v1", Model: "m1", TargetLanguage: "Korean", ReasoningMode: "none"})
	kOtherModelAndReasoning := translationConfigKey(TranslationSettings{Endpoint: "http://y:9999/v1", Model: "m2", TranslationModel: "m3", TargetLanguage: " korean ", ReasoningMode: "default"})
	kEnglish := translationConfigKey(TranslationSettings{Endpoint: "http://x/v1", Model: "m1", TargetLanguage: "English", ReasoningMode: "none"})
	if kEmpty != kOtherModelAndReasoning || kEnglish == kEmpty {
		t.Fatalf("unexpected config key behavior: empty=%s other=%s english=%s", kEmpty, kOtherModelAndReasoning, kEnglish)
	}

	// Legacy JSON without prefetchAhead, autoTranslate, or translationModel should migrate cleanly.
	legacyDir := t.TempDir()
	legacyJSON := `{"enabled":true,"endpoint":"http://macstudio:1234/v1","model":"qwen4-35b-a3b-uncensored","apiKey":"","targetLanguage":"Korean","reasoningMode":"none"}`
	if err := os.WriteFile(filepath.Join(legacyDir, "translation.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	migrated, err := NewTranslationStoreAt(legacyDir)
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Get().PrefetchAhead != defaultTranslationPrefetchAhead ||
		!migrated.Get().AutoTranslate ||
		migrated.Get().TranslationModel != "qwen4-35b-a3b-uncensored" {
		t.Fatalf("expected legacy migration defaults, got %+v", migrated.Get())
	}
}

func TestDetectContentBoundsAndPrepareImage(t *testing.T) {
	imgPath := makePaddedTestJPEG(t, "padded.jpg", 24)
	f, err := os.Open(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatal(err)
	}

	jpegBytes, crop, origBounds, err := prepareTranslationImage(img)
	if err != nil {
		t.Fatal(err)
	}
	if len(jpegBytes) == 0 {
		t.Fatalf("expected non-empty JPEG bytes")
	}
	if crop.Dx() >= origBounds.Dx() || crop.Dy() >= origBounds.Dy() {
		t.Fatalf("expected margin crop on padded test image, orig=%v crop=%v", origBounds, crop)
	}
}

func TestSampleBubbleColors(t *testing.T) {
	light := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			c := color.NRGBA{R: 250, G: 248, B: 245, A: 255}
			if x >= 15 && x <= 25 && y >= 10 && y <= 30 {
				c = color.NRGBA{R: 12, G: 12, B: 12, A: 255}
			}
			light.SetNRGBA(x, y, c)
		}
	}
	bg, fg := sampleBubbleColors(light, light.Bounds())
	if fg != "#111111" || bg == "#0c0c0c" {
		t.Fatalf("expected light bubble with dark text, got bg=%s fg=%s", bg, fg)
	}

	dark := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 40; x++ {
			c := color.NRGBA{R: 18, G: 18, B: 20, A: 255}
			if x >= 15 && x <= 25 && y >= 10 && y <= 30 {
				c = color.NRGBA{R: 245, G: 245, B: 245, A: 255}
			}
			dark.SetNRGBA(x, y, c)
		}
	}
	bgD, fgD := sampleBubbleColors(dark, dark.Bounds())
	if fgD != "#f7f7f7" || bgD == "#f5f5f5" {
		t.Fatalf("expected dark bubble with light text, got bg=%s fg=%s", bgD, fgD)
	}
}

func TestTranslationSchemaFieldOrder(t *testing.T) {
	raw, err := json.Marshal(buildTranslationSchema())
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	iBBox := strings.Index(s, `"bbox_2d"`)
	iSrc := strings.Index(s, `"source"`)
	iTrans := strings.Index(s, `"translation"`)
	if !(iBBox >= 0 && iBBox < iSrc && iSrc < iTrans) {
		t.Fatalf("expected bbox_2d < source < translation in schema, got: %s", s)
	}

	rawOCR, err := json.Marshal(buildDetectionOCRSchema())
	if err != nil {
		t.Fatal(err)
	}
	sOCR := string(rawOCR)
	oBBox := strings.Index(sOCR, `"bbox_2d"`)
	oSrc := strings.Index(sOCR, `"source"`)
	if !(oBBox >= 0 && oBBox < oSrc) || strings.Contains(sOCR, `"translation"`) {
		t.Fatalf("unexpected OCR schema: %s", sOCR)
	}

	rawText, err := json.Marshal(buildTextTranslationSchema())
	if err != nil {
		t.Fatal(err)
	}
	sText := string(rawText)
	if !strings.Contains(sText, `"translations"`) || !strings.Contains(sText, `"id"`) || !strings.Contains(sText, `"translation"`) {
		t.Fatalf("unexpected text translation schema: %s", sText)
	}
}

func TestTranslatePageMockServerCacheSingleflightAndFallback(t *testing.T) {
	var callCount atomic.Int32
	var sawReasoningNone atomic.Bool
	var forceSchemaReject atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"model-b"},{"id":"model-a"}]}`))
			return
		}
		if r.URL.Path == "/v1/chat/completions" && r.Method == http.MethodPost {
			bodyBytes, _ := io.ReadAll(r.Body)
			bodyStr := string(bodyBytes)
			if strings.Contains(bodyStr, `"reasoning_effort":"none"`) {
				sawReasoningNone.Store(true)
			}
			if forceSchemaReject.Load() && strings.Contains(bodyStr, `"response_format"`) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unsupported parameter response_format json_schema"}`))
				return
			}
			n := callCount.Add(1)
			time.Sleep(40 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = w.Write([]byte(`{
					"choices":[{
						"message":{
							"content":"{\"bubbles\":[{\"bbox_2d\":[100,100,400,300],\"source\":\"テスト\",\"translation\":\"테스트\"}]}"
						}
					}]
				}`))
				return
			}
			// Exercise <think>, markdown fence, and bare array fallback parsing.
			_, _ = w.Write([]byte(`{
				"choices":[{
					"message":{
						"content":"<think>reasoning</think>\n` + "```json" + `\n[{\"bbox_2d\":[200,200,500,400],\"text_content\":\"次\",\"korean\":\"다음\"}]\n` + "```" + `"
					}
				}]
			}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)

	modelsRes, err := svc.ListTranslationModels(srv.URL+"/v1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(modelsRes.Models) != 2 || modelsRes.Models[0] != "model-a" || modelsRes.Models[1] != "model-b" {
		t.Fatalf("unexpected models: %+v", modelsRes.Models)
	}

	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.openPath(makePaddedTestJPEG(t, "mock.jpg", 28), false); err != nil {
		t.Fatal(err)
	}

	// Concurrent requests for the same page must coalesce via singleflight.
	var wg sync.WaitGroup
	results := make([]*PageTranslation, 4)
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			results[slot], errs[slot] = svc.TranslatePage(0, false)
		}(i)
	}
	wg.Wait()
	for i := 0; i < 4; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent TranslatePage %d failed: %v", i, errs[i])
		}
		if len(results[i].Bubbles) != 1 || results[i].Bubbles[0].Translation != "테스트" {
			t.Fatalf("unexpected result %d: %+v", i, results[i])
		}
	}
	if callCount.Load() != 1 {
		t.Fatalf("expected 1 upstream call via singleflight, got %d", callCount.Load())
	}
	if !sawReasoningNone.Load() {
		t.Fatalf("expected reasoning_effort=none in upstream payload")
	}

	// Cached hit should not increment callCount.
	cached, err := svc.TranslatePage(0, false)
	if err != nil || len(cached.Bubbles) != 1 || callCount.Load() != 1 {
		t.Fatalf("expected cached hit without upstream call: err=%v calls=%d", err, callCount.Load())
	}

	// Forced call + HTTP 400 response_format fallback + bare-array parser.
	forceSchemaReject.Store(true)
	forced, err := svc.TranslatePage(0, true)
	if err != nil {
		t.Fatalf("forced fallback TranslatePage failed: %v", err)
	}
	if len(forced.Bubbles) != 1 || forced.Bubbles[0].Translation != "다음" {
		t.Fatalf("unexpected forced result: %+v", forced)
	}
	if callCount.Load() != 2 {
		t.Fatalf("expected 2 successful upstream calls, got %d", callCount.Load())
	}

	// Updating only PrefetchAhead must preserve cached page translations.
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
		PrefetchAhead:  5,
	}); err != nil {
		t.Fatal(err)
	}
	stillCached, err := svc.TranslatePage(0, false)
	if err != nil || len(stillCached.Bubbles) != 1 || callCount.Load() != 2 {
		t.Fatalf("expected cached translation preserved after PrefetchAhead change: err=%v calls=%d", err, callCount.Load())
	}
}

func TestTranslatePageRejectsNonStillImagesAndCancelsOnSwitch(t *testing.T) {
	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)

	if _, err := svc.openPath(filepath.Join("testdata", "media-fixture"), false); err != nil {
		t.Fatal(err)
	}
	comic, err := svc.openPath(filepath.Join("testdata", "media-fixture"), false)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range comic.Pages {
		if p.Mime == "image/gif" || !strings.HasPrefix(p.Mime, "image/") {
			if _, err := svc.TranslatePage(i, false); err != errTranslationUnsupported {
				t.Fatalf("page %d (%s): want errTranslationUnsupported, got %v", i, p.Mime, err)
			}
		}
	}

	// Cancellation when switching comics while an upstream request is blocked.
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			_, _ = io.Copy(io.Discard, r.Body)
			close(started)
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()

	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(makePaddedTestJPEG(t, "mock.jpg", 28), false); err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := svc.TranslatePage(0, false)
		errCh <- err
	}()

	<-started
	if _, err := svc.openPath(makePaddedTestJPEG(t, "cancel-b.jpg", 64), false); err != nil {
		t.Fatal(err)
	}
	select {
	case gotErr := <-errCh:
		if gotErr == nil {
			t.Fatalf("expected cancellation error when comic switched mid-request")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for canceled translation")
	}
}

func TestPruneTranslationFlights(t *testing.T) {
	var reqNum atomic.Int32
	page1Started := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		n := reqNum.Add(1)
		if n == 1 {
			close(page1Started)
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices":[{
				"message":{
					"content":"{\"bubbles\":[{\"bbox_2d\":[100,100,400,300],\"source\":\"次\",\"translation\":\"다음\"}]}"
				}
			}]
		}`))
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()

	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
		PrefetchAhead:  2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(filepath.Join("testdata", "reader-fixture"), false); err != nil {
		t.Fatal(err)
	}

	errCh1 := make(chan error, 1)
	go func() {
		_, err := svc.TranslatePage(1, false)
		errCh1 <- err
	}()
	<-page1Started

	// Calling PruneTranslationFlights keeping page 1 preserves it; keeping only page 2 cancels page 1.
	if err := svc.PruneTranslationFlights([]int{1, 2}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh1:
		t.Fatalf("page 1 should not have been canceled while in keepIndices, got %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	if err := svc.PruneTranslationFlights([]int{2}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh1:
		if err == nil {
			t.Fatalf("expected page 1 to be canceled when pruned")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for pruned page 1 translation to cancel")
	}

	res2, err := svc.TranslatePage(2, false)
	if err != nil {
		t.Fatalf("page 2 translation failed: %v", err)
	}
	if len(res2.Bubbles) != 1 || res2.Bubbles[0].Translation != "다음" {
		t.Fatalf("unexpected page 2 result: %+v", res2)
	}
}

func TestTranslationDiskCachePersistenceClearAndEviction(t *testing.T) {
	var upstreamCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		n := upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"bubbles\":[{\"bbox_2d\":[100,100,400,300],\"source\":\"初\",\"translation\":\"첫 번째\"}]}"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"bubbles\":[{\"bbox_2d\":[100,100,400,300],\"source\":\"再\",\"translation\":\"재번역\"}]}"}}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	imgPath := makePaddedTestJPEG(t, "disk-cache.jpg", 30)

	// Session 1: populates persistent disk cache.
	store1, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc1 := NewComicServiceWithStore(store1)
	if _, err := svc1.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
		PrefetchAhead:  2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc1.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}
	res1, err := svc1.TranslatePage(0, false)
	if err != nil {
		t.Fatalf("session 1 TranslatePage failed: %v", err)
	}
	if len(res1.Bubbles) != 1 || res1.Bubbles[0].Translation != "첫 번째" || upstreamCalls.Load() != 1 {
		t.Fatalf("unexpected session 1 result: %+v calls=%d", res1, upstreamCalls.Load())
	}

	// Session 2 (new ComicService on same dir): must hit disk cache with zero upstream calls.
	store2, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc2 := NewComicServiceWithStore(store2)
	if _, err := svc2.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}
	stats, err := svc2.GetTranslationCacheStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Entries != 1 || stats.Bytes <= 0 {
		t.Fatalf("expected 1 disk cache entry with positive bytes, got %+v", stats)
	}
	res2, err := svc2.TranslatePage(0, false)
	if err != nil {
		t.Fatalf("session 2 disk cache hit failed: %v", err)
	}
	if len(res2.Bubbles) != 1 || res2.Bubbles[0].Translation != "첫 번째" || upstreamCalls.Load() != 1 {
		t.Fatalf("expected disk cache hit without upstream call: res=%+v calls=%d", res2, upstreamCalls.Load())
	}

	// force=true bypasses disk cache read and overwrites disk cache.
	forced, err := svc2.TranslatePage(0, true)
	if err != nil {
		t.Fatalf("forced TranslatePage failed: %v", err)
	}
	if len(forced.Bubbles) != 1 || forced.Bubbles[0].Translation != "재번역" || upstreamCalls.Load() != 2 {
		t.Fatalf("expected forced overwrite: res=%+v calls=%d", forced, upstreamCalls.Load())
	}

	// ClearTranslationCache drops both memory and disk cache.
	if err := svc2.ClearTranslationCache(); err != nil {
		t.Fatal(err)
	}
	clearedStats, err := svc2.GetTranslationCacheStats()
	if err != nil {
		t.Fatal(err)
	}
	if clearedStats.Entries != 0 || clearedStats.Bytes != 0 {
		t.Fatalf("expected empty cache after clear, got %+v", clearedStats)
	}

	// Default limits: 1 GiB and 100,000 entries, with 2-hex-char sharding + legacy flat read compatibility.
	defaultDC, err := NewTranslationDiskCacheAt(filepath.Join(t.TempDir(), "defaults"), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if defaultDC.maxBytes != 1<<30 || defaultDC.maxEntries != 100_000 {
		t.Fatalf("unexpected default cache limits: bytes=%d entries=%d", defaultDC.maxBytes, defaultDC.maxEntries)
	}
	hexKey := "ab1234567890"
	if err := defaultDC.Put(hexKey, &PageTranslation{Model: "m", Bubbles: []TranslatedBubble{{Translation: "sharded"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(defaultDC.dir, "ab", hexKey+".json")); err != nil {
		t.Fatalf("expected sharded cache file under ab/: %v", err)
	}
	legacyKey := "cd9876543210"
	legacyBytes, err := json.Marshal(cachedDiskTranslation{
		SchemaVersion: translationDiskCacheSchemaVersion,
		Model:         "m",
		Bubbles:       []TranslatedBubble{{Translation: "legacy"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultDC.dir, legacyKey+".json"), legacyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := defaultDC.Get(legacyKey, 3); !ok || len(got.Bubbles) != 1 || got.Bubbles[0].Translation != "legacy" || got.PageIndex != 3 {
		t.Fatalf("expected legacy flat cache entry read, got ok=%v tr=%+v", ok, got)
	}

	// Bounded LRU eviction by maxEntries across both hex-sharded and flat keys.
	evictDir := filepath.Join(t.TempDir(), "evict")
	dc, err := NewTranslationDiskCacheAt(evictDir, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"aa01", "bb02", "cc03"} {
		if err := dc.Put(k, &PageTranslation{Model: "m", Bubbles: []TranslatedBubble{{Translation: k}}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := dc.Stats(); st.Entries != 2 {
		t.Fatalf("expected eviction down to 2 entries, got %d", st.Entries)
	}
	if _, ok := dc.Get("aa01", 0); ok {
		t.Fatalf("expected oldest entry aa01 to be evicted")
	}
	if _, ok := dc.Get("cc03", 0); !ok {
		t.Fatalf("expected newest entry cc03 to be retained")
	}
}

func makeBatchTestCBZ(t *testing.T, name string, pngShades []uint8, includeGIF bool) string {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), name)
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)

	for i, shade := range pngShades {
		w, err := zw.Create(filepath.ToSlash(filepath.Join("pages", string(rune('0'+i+1))+".png")))
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewNRGBA(image.Rect(0, 0, 120, 120))
		for y := 0; y < 120; y++ {
			for x := 0; x < 120; x++ {
				img.SetNRGBA(x, y, color.NRGBA{R: shade, G: shade, B: shade, A: 255})
			}
		}
		if err := png.Encode(w, img); err != nil {
			t.Fatal(err)
		}
	}
	if includeGIF {
		w, err := zw.Create("pages/9_anim.gif")
		if err != nil {
			t.Fatal(err)
		}
		pal := color.Palette{color.Black, color.White}
		gImg := image.NewPaletted(image.Rect(0, 0, 16, 16), pal)
		if err := gif.Encode(w, gImg, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return archivePath
}

func waitBatchDone(t *testing.T, svc *ComicService, jobID uint64) BatchTranslationStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.GetBatchTranslationStatus()
		if st.JobID == jobID && !st.Running {
			return st
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for batch job %d (last status: %+v)", jobID, svc.GetBatchTranslationStatus())
	return BatchTranslationStatus{}
}

func TestBatchArchiveTranslationAndCancel(t *testing.T) {
	var calls atomic.Int32
	var blockMode atomic.Bool
	enteredBlock := make(chan struct{}, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		if blockMode.Load() {
			select {
			case enteredBlock <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"content": `{"bubbles":[{"bbox_2d":[100,100,800,800],"source":"テスト","translation":"배치 번역"}]}`,
				},
			}},
		})
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()

	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}

	cbzPath := makeBatchTestCBZ(t, "sample.cbz", []uint8{20, 60, 100}, true)

	// Run 1: 3 PNGs translated via VLM + 1 GIF skipped.
	st1, err := svc.StartArchiveTranslation(cbzPath)
	if err != nil {
		t.Fatalf("StartArchiveTranslation failed: %v", err)
	}
	done1 := waitBatchDone(t, svc, st1.JobID)
	if done1.Total != 4 || done1.Completed != 4 || done1.Translated != 3 || done1.CachedHits != 0 || done1.Skipped != 1 || done1.Failed != 0 || done1.Canceled {
		t.Fatalf("unexpected run 1 status: %+v", done1)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 upstream VLM calls on run 1, got %d", calls.Load())
	}

	// Run 2: all 3 PNGs must hit disk cache with zero new upstream calls.
	st2, err := svc.StartArchiveTranslation(cbzPath)
	if err != nil {
		t.Fatalf("second StartArchiveTranslation failed: %v", err)
	}
	done2 := waitBatchDone(t, svc, st2.JobID)
	if done2.Total != 4 || done2.Completed != 4 || done2.CachedHits != 3 || done2.Translated != 0 || done2.Skipped != 1 || done2.Failed != 0 || done2.Canceled {
		t.Fatalf("unexpected run 2 status: %+v", done2)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected zero additional VLM calls on cached run 2, got %d total", calls.Load())
	}

	// Clear cache + blocking upstream -> CancelBatchTranslation must abort cleanly.
	if err := svc.ClearTranslationCache(); err != nil {
		t.Fatal(err)
	}
	blockMode.Store(true)
	st3, err := svc.StartArchiveTranslation(cbzPath)
	if err != nil {
		t.Fatalf("blocking StartArchiveTranslation failed: %v", err)
	}
	select {
	case <-enteredBlock:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for batch request to enter upstream handler")
	}
	_ = svc.CancelBatchTranslation()
	done3 := waitBatchDone(t, svc, st3.JobID)
	if !done3.Canceled || done3.Running {
		t.Fatalf("expected canceled finished batch state, got %+v", done3)
	}
}

func TestBatchArchiveTranslationQueueSkipAndRemove(t *testing.T) {
	var calls atomic.Int32
	var blockFirst atomic.Bool
	blockFirst.Store(true)
	enteredBlock := make(chan struct{}, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		if blockFirst.Load() {
			select {
			case enteredBlock <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"content": `{"bubbles":[{"bbox_2d":[100,100,800,800],"source":"セリフ","translation":"큐 번역"}]}`,
				},
			}},
		})
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()

	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}

	cbz1 := makeBatchTestCBZ(t, "vol1.cbz", []uint8{10, 20}, false)
	cbz2 := makeBatchTestCBZ(t, "vol2.cbz", []uint8{30, 40}, false)
	cbz3 := makeBatchTestCBZ(t, "vol3.cbz", []uint8{50, 60}, false)

	st1, err := svc.EnqueueArchiveTranslations([]string{cbz1})
	if err != nil {
		t.Fatalf("initial EnqueueArchiveTranslations failed: %v", err)
	}
	select {
	case <-enteredBlock:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first archive to enter upstream handler")
	}

	// Enqueue vol2, vol3, and duplicate vol1 while vol1 is still running.
	st2, err := svc.EnqueueArchiveTranslations([]string{cbz2, cbz3, cbz1})
	if err != nil {
		t.Fatalf("mid-run EnqueueArchiveTranslations failed: %v", err)
	}
	if st2.JobID != st1.JobID || !st2.Running || st2.TotalJobs != 3 || len(st2.Queue) != 2 {
		t.Fatalf("unexpected mid-run queue state: %+v", st2)
	}

	// Remove vol2 before it starts; vol3 remains queued.
	afterRemove := svc.RemoveQueuedArchiveTranslation(cbz2)
	if afterRemove.TotalJobs != 2 || len(afterRemove.Queue) != 1 || afterRemove.Queue[0].Path != cbz3 {
		t.Fatalf("unexpected state after RemoveQueuedArchiveTranslation: %+v", afterRemove)
	}

	// Unblock upcoming requests and skip blocked vol1 -> vol3 should complete without Canceled=true.
	blockFirst.Store(false)
	_ = svc.SkipCurrentBatchTranslation()

	done := waitBatchDone(t, svc, st1.JobID)
	if done.Canceled || done.Running || done.CompletedJobs != 2 || done.TotalJobs != 2 || done.Archive != cbz3 || done.Translated != 2 || done.Failed != 0 {
		t.Fatalf("unexpected final queue state after skip: %+v", done)
	}

	// Re-running vol3 must hit disk cache for both pages with no new VLM calls.
	callsBefore := calls.Load()
	stCached, err := svc.StartArchiveTranslation(cbz3)
	if err != nil {
		t.Fatalf("cached vol3 StartArchiveTranslation failed: %v", err)
	}
	doneCached := waitBatchDone(t, svc, stCached.JobID)
	if doneCached.CachedHits != 2 || doneCached.Translated != 0 || calls.Load() != callsBefore {
		t.Fatalf("expected disk cache hit for skipped-to vol3: done=%+v callsBefore=%d callsAfter=%d", doneCached, callsBefore, calls.Load())
	}
}

func TestGetCachedPageTranslationNoUpstreamCall(t *testing.T) {
	var upstreamCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"content": `{"bubbles":[{"bbox_2d":[100,100,800,800],"source":"テスト","translation":"캐시 전용"}]}`,
				},
			}},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	imgPath := makePaddedTestJPEG(t, "cached-only.jpg", 32)

	store1, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc1 := NewComicServiceWithStore(store1)
	if _, err := svc1.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		AutoTranslate:  false,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc1.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}

	// Cache miss must return (nil, nil) and never call upstream VLM.
	miss, err := svc1.GetCachedPageTranslation(0)
	if err != nil || miss != nil || upstreamCalls.Load() != 0 {
		t.Fatalf("expected cache miss with 0 VLM calls, got res=%+v err=%v calls=%d", miss, err, upstreamCalls.Load())
	}

	// Populate cache via explicit TranslatePage.
	tr, err := svc1.TranslatePage(0, false)
	if err != nil || len(tr.Bubbles) != 1 || upstreamCalls.Load() != 1 {
		t.Fatalf("expected explicit TranslatePage success: tr=%+v err=%v calls=%d", tr, err, upstreamCalls.Load())
	}

	// Fresh ComicService on same dir must hit disk cache via GetCachedPageTranslation with 0 upstream calls.
	store2, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc2 := NewComicServiceWithStore(store2)
	if _, err := svc2.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}
	hit, err := svc2.GetCachedPageTranslation(0)
	if err != nil || hit == nil || len(hit.Bubbles) != 1 || hit.Bubbles[0].Translation != "캐시 전용" || upstreamCalls.Load() != 1 {
		t.Fatalf("expected disk cache hit without upstream call, got res=%+v err=%v calls=%d", hit, err, upstreamCalls.Load())
	}

	// ClearTranslationCache must return GetCachedPageTranslation back to (nil, nil).
	if err := svc2.ClearTranslationCache(); err != nil {
		t.Fatal(err)
	}
	afterClear, err := svc2.GetCachedPageTranslation(0)
	if err != nil || afterClear != nil || upstreamCalls.Load() != 1 {
		t.Fatalf("expected miss after clear, got res=%+v err=%v calls=%d", afterClear, err, upstreamCalls.Load())
	}
}

func TestBatchQueuePersistenceAndAutoResume(t *testing.T) {
	var blockMode atomic.Bool
	blockMode.Store(true)
	enteredBlock := make(chan struct{}, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if blockMode.Load() {
			select {
			case enteredBlock <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"content": `{"bubbles":[{"bbox_2d":[100,100,800,800],"source":"テスト","translation":"재개 번역"}]}`,
				},
			}},
		})
	}))
	defer srv.Close()
	defer srv.CloseClientConnections()

	dir := t.TempDir()
	store1, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc1 := NewComicServiceWithStore(store1)
	if _, err := svc1.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}

	q1 := makeBatchTestCBZ(t, "resume1.cbz", []uint8{15}, false)
	q2 := makeBatchTestCBZ(t, "resume2.cbz", []uint8{45, 75}, false)

	st1, err := svc1.EnqueueArchiveTranslations([]string{q1, q2})
	if err != nil {
		t.Fatalf("EnqueueArchiveTranslations failed: %v", err)
	}
	select {
	case <-enteredBlock:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for blocked worker")
	}

	queueFile := filepath.Join(dir, "translation-queue.json")
	rawQueue, err := os.ReadFile(queueFile)
	if err != nil {
		t.Fatalf("expected persisted queue file %s: %v", queueFile, err)
	}
	var disk persistedBatchQueue
	if err := json.Unmarshal(rawQueue, &disk); err != nil {
		t.Fatalf("invalid queue JSON: %v", err)
	}
	if disk.SchemaVersion != batchQueueSchemaVersion || len(disk.Items) != 2 || disk.Items[0].Path != q1 || disk.Items[1].Path != q2 {
		t.Fatalf("unexpected persisted queue contents: %+v", disk)
	}

	// Cancel removes the persisted queue file cleanly.
	_ = svc1.CancelBatchTranslation()
	_ = waitBatchDone(t, svc1, st1.JobID)
	if _, err := os.Stat(queueFile); !os.IsNotExist(err) {
		t.Fatalf("expected queue file removed after cancel, got stat err=%v", err)
	}

	// Simulate an ungraceful shutdown with a stale nonexistent entry + q1 + q2 on disk.
	disk.Items = append([]BatchQueueItem{{Path: filepath.Join(dir, "missing.cbz"), Title: "missing"}}, disk.Items...)
	rawWithMissing, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queueFile, rawWithMissing, 0o600); err != nil {
		t.Fatal(err)
	}

	blockMode.Store(false)
	store2, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc2 := NewComicServiceWithStore(store2)
	resumed, err := svc2.resumePersistedBatchTranslation()
	if err != nil {
		t.Fatalf("resumePersistedBatchTranslation failed: %v", err)
	}
	if resumed == nil || !resumed.Running || resumed.TotalJobs != 2 || resumed.Archive != q1 {
		t.Fatalf("unexpected resumed batch status: %+v", resumed)
	}

	done := waitBatchDone(t, svc2, resumed.JobID)
	if done.Running || done.Canceled || done.CompletedJobs != 2 || done.TotalJobs != 2 || done.Archive != q2 || done.Translated != 2 || done.Failed != 0 {
		t.Fatalf("unexpected completed resumed batch status: %+v", done)
	}
	if _, err := os.Stat(queueFile); !os.IsNotExist(err) {
		t.Fatalf("expected queue file removed once resumed queue finishes, got stat err=%v", err)
	}

	// Re-running resumePersistedBatchTranslation must be an idempotent no-op.
	again, err := svc2.resumePersistedBatchTranslation()
	if err != nil || again != nil {
		t.Fatalf("expected second resume call to be a no-op, got status=%+v err=%v", again, err)
	}
}

func TestTranslatePageTwoStageSplitModels(t *testing.T) {
	var ocrCalls atomic.Int32
	var trCalls atomic.Int32
	var emptyOCR atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Model {
		case "ocr-vision-model":
			ocrCalls.Add(1)
			if len(req.Messages) < 2 || !strings.Contains(string(req.Messages[1].Content), `"image_url"`) {
				http.Error(w, "expected image_url for OCR model", http.StatusBadRequest)
				return
			}
			if emptyOCR.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"choices": []map[string]any{{
						"message": map[string]any{"content": `{"bubbles":[]}`},
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"content": `{"bubbles":[{"bbox_2d":[100,100,450,450],"source":"おはよう"},{"bbox_2d":[520,520,880,880],"source":"ありがとう"}]}`,
					},
				}},
			})
		case "text-translator-model":
			trCalls.Add(1)
			if len(req.Messages) < 2 || strings.Contains(string(req.Messages[1].Content), `"image_url"`) {
				http.Error(w, "text translator must not receive image_url", http.StatusBadRequest)
				return
			}
			msgText := string(req.Messages[1].Content)
			if !strings.Contains(msgText, "おはよう") || !strings.Contains(msgText, "ありがとう") {
				http.Error(w, "missing extracted source texts in translation prompt", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"content": `{"translations":[{"id":0,"translation":"좋은 아침"},{"id":1,"translation":"고마워"}]}`,
					},
				}},
			})
		default:
			http.Error(w, "unexpected model: "+req.Model, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	imgPath := makePaddedTestJPEG(t, "split-models.jpg", 26)
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:          true,
		Endpoint:         srv.URL + "/v1",
		Model:            "ocr-vision-model",
		TranslationModel: "text-translator-model",
		TargetLanguage:   "Korean",
		ReasoningMode:    "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}

	res, err := svc.TranslatePage(0, false)
	if err != nil {
		t.Fatalf("two-stage TranslatePage failed: %v", err)
	}
	if ocrCalls.Load() != 1 || trCalls.Load() != 1 {
		t.Fatalf("expected 1 OCR + 1 translation call, got ocr=%d tr=%d", ocrCalls.Load(), trCalls.Load())
	}
	if res.Model != "ocr-vision-model -> text-translator-model" {
		t.Fatalf("unexpected combined Model field: %q", res.Model)
	}
	if len(res.Bubbles) != 2 ||
		res.Bubbles[0].Source != "おはよう" || res.Bubbles[0].Translation != "좋은 아침" ||
		res.Bubbles[1].Source != "ありがとう" || res.Bubbles[1].Translation != "고마워" {
		t.Fatalf("unexpected merged bubbles: %+v", res.Bubbles)
	}

	// Second call hits memory cache cleanly without extra calls.
	cached, err := svc.TranslatePage(0, false)
	if err != nil || len(cached.Bubbles) != 2 || ocrCalls.Load() != 1 || trCalls.Load() != 1 {
		t.Fatalf("expected cache hit with no extra calls, got res=%+v err=%v ocr=%d tr=%d", cached, err, ocrCalls.Load(), trCalls.Load())
	}

	// Empty OCR output (0 bubbles) must skip Stage 2 text translation call.
	emptyOCR.Store(true)
	resEmpty, err := svc.TranslatePage(0, true)
	if err != nil {
		t.Fatalf("empty OCR forced TranslatePage failed: %v", err)
	}
	if len(resEmpty.Bubbles) != 0 || ocrCalls.Load() != 2 || trCalls.Load() != 1 {
		t.Fatalf("expected 0 bubbles and Stage 2 skipped, got bubbles=%d ocr=%d tr=%d", len(resEmpty.Bubbles), ocrCalls.Load(), trCalls.Load())
	}
}

func TestTranslatePageRetriesTruncatedJSONOnce(t *testing.T) {
	var calls atomic.Int32
	var sawMaxTokens atomic.Bool
	var alwaysTruncate atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var raw map[string]any
		if err := json.Unmarshal(body, &raw); err == nil {
			if _, ok := raw["max_tokens"]; ok {
				sawMaxTokens.Store(true)
			}
		}
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if alwaysTruncate.Load() || n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{"content": `{"bubbles":[{"bbox_2d":[100,100`},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"content": `{"bubbles":[{"bbox_2d":[120,140,480,500],"source":"テスト","translation":"재시도 성공"}]}`,
				},
			}},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	imgPath := makePaddedTestJPEG(t, "retry-truncated.jpg", 28)
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       srv.URL + "/v1",
		Model:          "gemma4-26b-a4b-qat-uncensored-hauhaucs-balanced-mtp",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}

	// Attempt 1 returns truncated JSON -> automatically retries once and succeeds on attempt 2.
	res, err := svc.TranslatePage(0, false)
	if err != nil {
		t.Fatalf("expected retry to recover from truncated JSON, got err=%v", err)
	}
	if sawMaxTokens.Load() {
		t.Fatalf("expected outgoing request to omit max_tokens")
	}
	if calls.Load() != 2 || len(res.Bubbles) != 1 || res.Bubbles[0].Translation != "재시도 성공" {
		t.Fatalf("unexpected retry outcome: calls=%d res=%+v", calls.Load(), res)
	}

	// If both attempts fail JSON parsing, return an error without caching.
	alwaysTruncate.Store(true)
	if err := svc.ClearTranslationCache(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TranslatePage(0, false); err == nil {
		t.Fatalf("expected parse error after retries exhausted")
	}
	if calls.Load() != 4 {
		t.Fatalf("expected 2 attempts on failing call (total 4), got %d", calls.Load())
	}
	cached, err := svc.GetCachedPageTranslation(0)
	if err != nil || cached != nil {
		t.Fatalf("expected failed translation not to be cached, got cached=%+v err=%v", cached, err)
	}
}

func TestLiveMacstudioTranslation(t *testing.T) {
	if os.Getenv("KOMIKA_LIVE_VLM_TEST") != "1" {
		t.Skip("set KOMIKA_LIVE_VLM_TEST=1 to run live macstudio VLM integration test")
	}
	for _, name := range []string{"K1466567_g5_144301.jpg", "K1466567_g2_144301.jpg"} {
		if _, err := os.Stat(filepath.Join("testdata", name)); err != nil {
			t.Skipf("live fixture %s not present", name)
		}
	}
	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:        true,
		Endpoint:       "http://macstudio:1234/v1",
		Model:          "qwen4-35b-a3b-uncensored",
		TargetLanguage: "Korean",
		ReasoningMode:  "none",
	}); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"K1466567_g5_144301.jpg", "K1466567_g2_144301.jpg"} {
		if _, err := svc.openPath(filepath.Join("testdata", name), false); err != nil {
			t.Fatal(err)
		}
		res, err := svc.TranslatePage(0, true)
		if err != nil {
			t.Fatalf("%s TranslatePage failed: %v", name, err)
		}
		if len(res.Bubbles) == 0 {
			t.Fatalf("%s returned 0 bubbles", name)
		}
		t.Logf("%s -> %d bubbles", name, len(res.Bubbles))
		for i, b := range res.Bubbles {
			if b.Width <= 0 || b.Height <= 0 || strings.TrimSpace(b.Translation) == "" {
				t.Fatalf("%s bubble %d invalid: %+v", name, i, b)
			}
			t.Logf("  [%d] (%.3f,%.3f %.3fx%.3f) bg=%s fg=%s src=%q -> %q",
				i, b.X, b.Y, b.Width, b.Height, b.BackgroundColor, b.TextColor, b.Source, b.Translation)
		}
	}
}

func TestMapRawBubblesMaskAndYXYXCorrection(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 400, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 400; x++ {
			v := uint8(95)
			if (x/3+y/3)%2 == 0 {
				v = 145
			}
			img.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
		}
	}
	// White oval bubble centered at (280, 90) so yxyx [50, 220, 130, 340] -> 0..1000 matches (220..340, 50..130).
	cx, cy, rx, ry := 280.0, 90.0, 58.0, 46.0
	for y := 35; y < 145; y++ {
		for x := 215; x < 345; x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			d := dx*dx + dy*dy
			if d <= 0.88 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else if d <= 1.04 {
				img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 15, B: 15, A: 255})
			}
		}
	}
	for _, x := range []int{262, 294} {
		for y := 65; y < 115; y++ {
			for xx := x; xx < x+10; xx++ {
				img.SetNRGBA(xx, y, color.NRGBA{R: 18, G: 18, B: 18, A: 255})
			}
		}
	}

	bounds := img.Bounds()
	// Feed coordinates in swapped [y1, x1, y2, x2] order (normalized 0..1000).
	raw := []rawVLMBubble{{
		BBox2D:      []float64{125, 550, 325, 850}, // y=50..130, x=220..340
		Source:      "セリフ",
		Translation: "대사",
	}}
	out, err := mapRawBubblesToNormalized(raw, img, bounds, bounds, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("expected 1 mapped bubble, got %d", len(out))
	}
	b := out[0]
	if !strings.HasPrefix(b.MaskDataURL, "data:image/png;base64,") {
		t.Fatalf("expected generated PNG mask data URL, got %q", b.MaskDataURL)
	}
	if b.MaskWidth <= 0 || b.MaskHeight <= 0 {
		t.Fatalf("expected valid mask rect, got (%f,%f %fx%f)", b.MaskX, b.MaskY, b.MaskWidth, b.MaskHeight)
	}
	if b.X < 0.55 || b.Y > 0.25 {
		t.Fatalf("expected yxyx correction to place bubble top-right, got x=%.3f y=%.3f", b.X, b.Y)
	}
	if b.TextColor != "#111111" {
		t.Fatalf("expected dark text color, got %s", b.TextColor)
	}
}

func TestUpdatePageTranslationBubblesPersistsToDiskCache(t *testing.T) {
	imgPath := makePaddedTestJPEG(t, "edit_bubble.jpg", 40)
	dir := t.TempDir()
	store, err := NewLibraryStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"bubbles\":[{\"bbox_2d\":[200,200,450,450],\"source\":\"テスト\",\"translation\":\"테스트\"}]}"}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	svc := NewComicServiceWithStore(store)
	if _, err := svc.UpdateTranslationSettings(TranslationSettings{
		Enabled:          true,
		Endpoint:         srv.URL + "/v1",
		Model:            "m-ocr",
		TranslationModel: "m-ocr",
		TargetLanguage:   "Korean",
		ReasoningMode:    "none",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}
	initial, err := svc.TranslatePage(0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Bubbles) != 1 {
		t.Fatalf("expected 1 bubble, got %d", len(initial.Bubbles))
	}

	edited := initial.Bubbles[0]
	edited.X = 0.92
	edited.Y = 0.88
	edited.Width = 0.20
	edited.Height = 0.25
	edited.MaskDataURL = "data:image/png;base64,AAAA"

	updated, err := svc.UpdatePageTranslationBubbles(0, []TranslatedBubble{edited})
	if err != nil {
		t.Fatal(err)
	}
	// Clamped so X + Width <= 1 and Y + Height <= 1, and stale mask at non-bubble region is cleared.
	ub := updated.Bubbles[0]
	if math.Abs(ub.X-0.80) > 1e-6 || math.Abs(ub.Y-0.75) > 1e-6 || ub.Width != 0.20 || ub.Height != 0.25 {
		t.Fatalf("expected user-adjusted rect preserved after clamp, got %+v", ub)
	}
	if ub.MaskDataURL != "" || ub.MaskWidth != 0 || ub.MaskHeight != 0 {
		t.Fatalf("expected stale mask cleared after moving bubble off solid interior, got %+v", ub)
	}

	// Clear memory cache and confirm disk cache serves the edited coordinates on reload.
	svc.mu.Lock()
	svc.translationCache = make(map[translationCacheKey]*PageTranslation)
	svc.mu.Unlock()

	reloaded, err := svc.GetCachedPageTranslation(0)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded == nil || len(reloaded.Bubbles) != 1 || reloaded.Bubbles[0].X != ub.X || reloaded.Bubbles[0].Y != ub.Y {
		t.Fatalf("expected persisted bubble coordinates from disk cache, got %+v", reloaded)
	}
}

func TestCachedTranslationRefreshesBackgroundFromPixels(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 240, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 240; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 50, G: 50, B: 50, A: 255})
		}
	}
	cx, cy, rx, ry := 120.0, 120.0, 72.0, 82.0
	for y := 25; y < 215; y++ {
		for x := 35; x < 205; x++ {
			dx := (float64(x) - cx) / rx
			dy := (float64(y) - cy) / ry
			d := dx*dx + dy*dy
			if d <= 0.88 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else if d <= 1.04 {
				img.SetNRGBA(x, y, color.NRGBA{R: 15, G: 15, B: 15, A: 255})
			}
		}
	}
	for _, x := range []int{96, 130} {
		for y := 75; y < 165; y++ {
			for xx := x; xx < x+12; xx++ {
				img.SetNRGBA(xx, y, color.NRGBA{R: 18, G: 18, B: 18, A: 255})
			}
		}
	}

	imgPath := filepath.Join(t.TempDir(), "clean_bubble.png")
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := NewLibraryStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewComicServiceWithStore(store)
	cfg := TranslationSettings{
		Enabled:          true,
		Endpoint:         "http://127.0.0.1:1/v1", // Unreachable: guarantees 0 network calls on cache hit.
		Model:            "qwen4-35b-a3b-uncensored",
		TranslationModel: "gemma4-26b-a4b-qat-uncensored-hauhaucs-balanced-mtp",
		TargetLanguage:   "Korean",
		ReasoningMode:    "none",
	}
	savedCfg, err := svc.UpdateTranslationSettings(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.openPath(imgPath, false); err != nil {
		t.Fatal(err)
	}

	slot, err := svc.acquireSourceLease()
	if err != nil {
		t.Fatal(err)
	}
	ps, err := slot.source.StreamPage(0)
	if err != nil {
		svc.releaseSourceLease(slot)
		t.Fatal(err)
	}
	imgHash, err := hashPageStream(ps)
	svc.releaseSourceLease(slot)
	if err != nil {
		t.Fatal(err)
	}

	const wantX, wantY, wantW, wantH = 0.25, 0.20, 0.50, 0.60
	diskKey := translationDiskKey(imgHash, translationConfigKey(*savedCfg))
	stale := &PageTranslation{
		PageIndex: 0,
		Model:     "stale-model",
		Bubbles: []TranslatedBubble{{
			X:               wantX,
			Y:               wantY,
			Width:           wantW,
			Height:          wantH,
			Source:          "テスト",
			Translation:     "테스트",
			BackgroundColor: "#ebebeb",
			TextColor:       "#777777",
			MaskX:           0.1,
			MaskY:           0.1,
			MaskWidth:       0.2,
			MaskHeight:      0.2,
			MaskDataURL:     "data:image/png;base64,STALE",
		}},
	}
	if err := svc.translationDiskCache.Put(diskKey, stale); err != nil {
		t.Fatal(err)
	}

	// 1. GetCachedPageTranslation must re-analyze pixels and replace stale #ebebeb / STALE mask.
	gotCached, err := svc.GetCachedPageTranslation(0)
	if err != nil {
		t.Fatal(err)
	}
	if gotCached == nil || len(gotCached.Bubbles) != 1 {
		t.Fatalf("expected 1 cached bubble, got %+v", gotCached)
	}
	b1 := gotCached.Bubbles[0]
	if b1.BackgroundColor != "#ffffff" || b1.TextColor != "#111111" {
		t.Fatalf("expected refreshed #ffffff/#111111 colors, got bg=%s fg=%s", b1.BackgroundColor, b1.TextColor)
	}
	if !strings.HasPrefix(b1.MaskDataURL, "data:image/png;base64,") || b1.MaskDataURL == "data:image/png;base64,STALE" {
		t.Fatalf("expected fresh PNG mask data URL, got %q", b1.MaskDataURL)
	}
	if b1.X != wantX || b1.Y != wantY || b1.Width != wantW || b1.Height != wantH {
		t.Fatalf("expected bubble rect preserved on refresh, got (%f,%f %fx%f)", b1.X, b1.Y, b1.Width, b1.Height)
	}

	// 2. Clear memory cache and verify TranslatePage(0, false) also refreshes from pixels with 0 network calls.
	svc.mu.Lock()
	svc.translationCache = make(map[translationCacheKey]*PageTranslation)
	svc.mu.Unlock()

	gotTr, err := svc.TranslatePage(0, false)
	if err != nil {
		t.Fatal(err)
	}
	if gotTr == nil || len(gotTr.Bubbles) != 1 {
		t.Fatalf("expected 1 translated bubble from disk cache, got %+v", gotTr)
	}
	b2 := gotTr.Bubbles[0]
	if b2.BackgroundColor != "#ffffff" || b2.TextColor != "#111111" {
		t.Fatalf("expected TranslatePage cache hit to refresh colors, got bg=%s fg=%s", b2.BackgroundColor, b2.TextColor)
	}
	if !strings.HasPrefix(b2.MaskDataURL, "data:image/png;base64,") || b2.MaskDataURL == "data:image/png;base64,STALE" {
		t.Fatalf("expected TranslatePage cache hit to refresh mask, got %q", b2.MaskDataURL)
	}
	if b2.X != wantX || b2.Y != wantY || b2.Width != wantW || b2.Height != wantH {
		t.Fatalf("expected bubble rect preserved in TranslatePage, got (%f,%f %fx%f)", b2.X, b2.Y, b2.Width, b2.Height)
	}
}
