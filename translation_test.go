package main

import (
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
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
	if got.Enabled {
		t.Fatalf("expected translation disabled by default")
	}
	if got.Endpoint != defaultTranslationEndpoint || got.Model != defaultTranslationModel || got.ReasoningMode != "none" || got.PrefetchAhead != defaultTranslationPrefetchAhead {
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
		Enabled:        true,
		Endpoint:       "http://127.0.0.1:8080/v1/",
		Model:          "custom-vlm",
		APIKey:         "secret-key",
		TargetLanguage: "English",
		ReasoningMode:  "default",
		PrefetchAhead:  0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Endpoint != "http://127.0.0.1:8080/v1" || updated.PrefetchAhead != 0 {
		t.Fatalf("unexpected updated settings: %+v", updated)
	}

	reloaded, err := NewTranslationStoreAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Get() != updated {
		t.Fatalf("reloaded mismatch: got %+v want %+v", reloaded.Get(), updated)
	}

	// Legacy JSON without prefetchAhead should migrate cleanly to default (2).
	legacyDir := t.TempDir()
	legacyJSON := `{"enabled":true,"endpoint":"http://macstudio:1234/v1","model":"qwen4-35b-a3b-uncensored","apiKey":"","targetLanguage":"Korean","reasoningMode":"none"}`
	if err := os.WriteFile(filepath.Join(legacyDir, "translation.json"), []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	migrated, err := NewTranslationStoreAt(legacyDir)
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Get().PrefetchAhead != defaultTranslationPrefetchAhead {
		t.Fatalf("expected legacy migration prefetchAhead=%d, got %d", defaultTranslationPrefetchAhead, migrated.Get().PrefetchAhead)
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

	// Bounded LRU eviction by maxEntries.
	evictDir := filepath.Join(t.TempDir(), "evict")
	dc, err := NewTranslationDiskCacheAt(evictDir, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"k1", "k2", "k3"} {
		if err := dc.Put(k, &PageTranslation{Model: "m", Bubbles: []TranslatedBubble{{Translation: k}}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := dc.Stats(); st.Entries != 2 {
		t.Fatalf("expected eviction down to 2 entries, got %d", st.Entries)
	}
	if _, ok := dc.Get("k1", 0); ok {
		t.Fatalf("expected oldest entry k1 to be evicted")
	}
	if _, ok := dc.Get("k3", 0); !ok {
		t.Fatalf("expected newest entry k3 to be retained")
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
