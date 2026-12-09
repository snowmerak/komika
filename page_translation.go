package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
)

const (
	translationTimeout          = 5 * time.Minute
	translationModelsTimeout    = 10 * time.Second
	translationMinLongSide      = 1120
	translationMaxLongSide      = 1600
	translationMaxUpscaleFactor = 2.0
	translationMaxResponseBytes = 16 << 20
	translationParseRetryCount  = 2
	marginColorTolerance        = 14
)

var errTranslationUnsupported = errors.New("page does not support image translation")

// TranslatedBubble describes one localized speech bubble or narration box in normalized [0..1] page coordinates.
type TranslatedBubble struct {
	X               float64 `json:"x"`
	Y               float64 `json:"y"`
	Width           float64 `json:"width"`
	Height          float64 `json:"height"`
	Source          string  `json:"source"`
	Translation     string  `json:"translation"`
	BackgroundColor string  `json:"backgroundColor,omitempty"`
	TextColor       string  `json:"textColor,omitempty"`
	MaskX           float64 `json:"maskX,omitempty"`
	MaskY           float64 `json:"maskY,omitempty"`
	MaskWidth       float64 `json:"maskWidth,omitempty"`
	MaskHeight      float64 `json:"maskHeight,omitempty"`
	MaskDataURL     string  `json:"maskDataUrl,omitempty"`
}

// PageTranslation holds all detected and translated dialogue boxes for one page.
type PageTranslation struct {
	PageIndex int                `json:"pageIndex"`
	Model     string             `json:"model"`
	Bubbles   []TranslatedBubble `json:"bubbles"`
}

// TranslationModelsResult returns available model IDs from an OpenAI-compatible endpoint.
type TranslationModelsResult struct {
	Models []string `json:"models"`
}

type translationCacheKey struct {
	generation uint64
	pageIndex  int
	configKey  string
}

type translationFlight struct {
	done   chan struct{}
	cancel context.CancelFunc
	result *PageTranslation
	err    error
}

func initTranslationState(s *ComicService) {
	if s.translationSem == nil {
		s.translationSem = make(chan struct{}, 1)
	}
	if s.translationCache == nil {
		s.translationCache = make(map[translationCacheKey]*PageTranslation)
	}
	if s.translationInflight == nil {
		s.translationInflight = make(map[translationCacheKey]*translationFlight)
	}
	if s.translationClient == nil {
		s.translationClient = &http.Client{Timeout: translationTimeout}
	}
	if s.translationStore == nil {
		dir := ""
		if s.store != nil && s.store.path != "" {
			dir = filepath.Dir(s.store.path)
		}
		if dir == "" {
			if cfg, err := os.UserConfigDir(); err == nil {
				dir = filepath.Join(cfg, "komika")
			} else {
				dir = os.TempDir()
			}
		}
		if store, err := NewTranslationStoreAt(dir); err == nil {
			s.translationStore = store
		}
	}
	if s.batchQueuePath == "" {
		var dir string
		switch {
		case s.translationStore != nil && s.translationStore.path != "":
			dir = filepath.Dir(s.translationStore.path)
		case s.store != nil && s.store.path != "":
			dir = filepath.Dir(s.store.path)
		default:
			if cfg, err := os.UserConfigDir(); err == nil {
				dir = filepath.Join(cfg, "komika")
			} else {
				dir = os.TempDir()
			}
		}
		s.batchQueuePath = filepath.Join(dir, "translation-queue.json")
	}
	if s.translationDiskCache == nil {
		if s.store != nil && s.store.path != "" {
			if dc, err := NewTranslationDiskCacheAt(filepath.Join(filepath.Dir(s.store.path), "translation-cache"), 0, 0); err == nil {
				s.translationDiskCache = dc
			}
		} else if dc, err := NewTranslationDiskCache(); err == nil {
			s.translationDiskCache = dc
		}
	}
}

func (s *ComicService) ensureTranslationStore() (*TranslationStore, error) {
	s.mu.Lock()
	initTranslationState(s)
	store := s.translationStore
	s.mu.Unlock()
	if store == nil {
		return nil, errors.New("translation store unavailable")
	}
	return store, nil
}

// invalidateTranslationCacheLocked cancels in-flight translation requests and clears cached results.
// Caller must hold s.mu.
func (s *ComicService) invalidateTranslationCacheLocked() {
	for _, flight := range s.translationInflight {
		if flight != nil && flight.cancel != nil {
			flight.cancel()
		}
	}
	clear(s.translationCache)
}

func clonePageTranslation(src *PageTranslation) *PageTranslation {
	if src == nil {
		return nil
	}
	bubbles := make([]TranslatedBubble, len(src.Bubbles))
	copy(bubbles, src.Bubbles)
	return &PageTranslation{
		PageIndex: src.PageIndex,
		Model:     src.Model,
		Bubbles:   bubbles,
	}
}

// GetTranslationSettings returns the persisted translation settings.
func (s *ComicService) GetTranslationSettings() (*TranslationSettings, error) {
	store, err := s.ensureTranslationStore()
	if err != nil {
		return nil, err
	}
	cfg := store.Get()
	return &cfg, nil
}

// UpdateTranslationSettings validates and persists translation settings, invalidating cache on model/prompt config changes.
func (s *ComicService) UpdateTranslationSettings(settings TranslationSettings) (*TranslationSettings, error) {
	store, err := s.ensureTranslationStore()
	if err != nil {
		return nil, err
	}
	prev := store.Get()
	updated, err := store.Update(settings)
	if err != nil {
		return nil, err
	}
	if translationConfigKey(prev) != translationConfigKey(updated) {
		s.mu.Lock()
		s.invalidateTranslationCacheLocked()
		s.mu.Unlock()
	}
	return &updated, nil
}

// GetTranslationCacheStats returns the current entry count and byte size of the disk translation cache.
func (s *ComicService) GetTranslationCacheStats() (*TranslationCacheStats, error) {
	s.mu.Lock()
	initTranslationState(s)
	dc := s.translationDiskCache
	s.mu.Unlock()
	if dc == nil {
		return &TranslationCacheStats{}, nil
	}
	stats := dc.Stats()
	return &stats, nil
}

// ClearTranslationCache cancels active translations and drops all cached page translations (memory and disk).
func (s *ComicService) ClearTranslationCache() error {
	s.mu.Lock()
	initTranslationState(s)
	s.invalidateTranslationCacheLocked()
	dc := s.translationDiskCache
	s.mu.Unlock()
	if dc != nil {
		return dc.Clear()
	}
	return nil
}

// PruneTranslationFlights cancels in-flight translations whose page index is not in keepIndices,
// allowing distant stale prefetches to yield the VLM worker slot when the reader jumps pages.
func (s *ComicService) PruneTranslationFlights(keepIndices []int) error {
	keep := make(map[int]struct{}, len(keepIndices))
	for _, idx := range keepIndices {
		keep[idx] = struct{}{}
	}
	s.mu.Lock()
	initTranslationState(s)
	for key, flight := range s.translationInflight {
		if _, ok := keep[key.pageIndex]; ok {
			continue
		}
		if flight != nil && flight.cancel != nil {
			flight.cancel()
		}
	}
	s.mu.Unlock()
	return nil
}

// ListTranslationModels queries GET <endpoint>/models on an OpenAI-compatible server.
func (s *ComicService) ListTranslationModels(endpoint string, apiKey string) (*TranslationModelsResult, error) {
	base, err := validateTranslationEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), translationModelsTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	s.mu.Lock()
	initTranslationState(s)
	client := s.translationClient
	s.mu.Unlock()

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch models: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, translationMaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read models response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("models endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}
	models := make([]string, 0, len(parsed.Data))
	seen := make(map[string]struct{}, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	sort.Strings(models)
	return &TranslationModelsResult{Models: models}, nil
}

// GetCachedPageTranslation returns a memory- or disk-cached page translation without invoking the VLM.
func (s *ComicService) GetCachedPageTranslation(index int) (*PageTranslation, error) {
	store, err := s.ensureTranslationStore()
	if err != nil {
		return nil, err
	}

	slot, err := s.acquireSourceLease()
	if err != nil {
		return nil, err
	}
	defer s.releaseSourceLease(slot)

	if index < 0 || index >= slot.source.PageCount() {
		return nil, errPageOutOfRange
	}
	desc := slot.source.PageDescriptor(index)
	mime := strings.ToLower(strings.TrimSpace(desc.Mime))
	if !strings.HasPrefix(mime, "image/") || mime == "image/gif" {
		return nil, nil
	}

	cfg := store.Get()
	cfgKey := translationConfigKey(cfg)
	key := translationCacheKey{
		generation: slot.generation,
		pageIndex:  index,
		configKey:  cfgKey,
	}

	s.mu.Lock()
	if s.active == nil || s.active.generation != slot.generation {
		s.mu.Unlock()
		return nil, errNoActiveComic
	}
	if cached := s.translationCache[key]; cached != nil {
		out := clonePageTranslation(cached)
		s.mu.Unlock()
		return out, nil
	}
	diskCache := s.translationDiskCache
	s.mu.Unlock()

	if diskCache == nil {
		return nil, nil
	}
	ps, err := slot.source.StreamPage(index)
	if err != nil {
		return nil, err
	}
	imgHash, hashErr := hashPageStream(ps)
	if hashErr != nil || imgHash == "" {
		return nil, nil
	}
	diskKey := translationDiskKey(imgHash, cfgKey)
	cached, ok := diskCache.Get(diskKey, index)
	if !ok || cached == nil {
		return nil, nil
	}
	if len(cached.Bubbles) > 0 {
		if img, decErr := s.decodeUpscalePage(slot, index, ps); decErr == nil && img != nil {
			refreshBubbleVisuals(img, cached.Bubbles)
		}
	}

	s.mu.Lock()
	if s.active != nil && s.active.generation == slot.generation {
		s.translationCache[key] = clonePageTranslation(cached)
	}
	s.mu.Unlock()
	return clonePageTranslation(cached), nil
}

// TranslatePage detects speech bubbles, transcribes original text, and translates a still image page.
func (s *ComicService) TranslatePage(index int, force bool) (*PageTranslation, error) {
	store, err := s.ensureTranslationStore()
	if err != nil {
		return nil, err
	}

	slot, err := s.acquireSourceLease()
	if err != nil {
		return nil, err
	}
	defer s.releaseSourceLease(slot)

	if index < 0 || index >= slot.source.PageCount() {
		return nil, errPageOutOfRange
	}
	desc := slot.source.PageDescriptor(index)
	mime := strings.ToLower(strings.TrimSpace(desc.Mime))
	if !strings.HasPrefix(mime, "image/") || mime == "image/gif" {
		return nil, errTranslationUnsupported
	}

	cfg := store.Get()
	cfgKey := translationConfigKey(cfg)
	key := translationCacheKey{
		generation: slot.generation,
		pageIndex:  index,
		configKey:  cfgKey,
	}

	for {
		s.mu.Lock()
		if s.active == nil || s.active.generation != slot.generation {
			s.mu.Unlock()
			return nil, errNoActiveComic
		}
		if !force {
			if cached := s.translationCache[key]; cached != nil {
				out := clonePageTranslation(cached)
				s.mu.Unlock()
				return out, nil
			}
		}
		if flight := s.translationInflight[key]; flight != nil {
			s.mu.Unlock()
			<-flight.done
			if force && flight.err != nil {
				// Retry once on our own flight when an earlier forced call failed/canceled.
				force = false
				continue
			}
			if flight.err != nil {
				return nil, flight.err
			}
			return clonePageTranslation(flight.result), nil
		}

		ctx, cancel := context.WithTimeout(context.Background(), translationTimeout)
		flight := &translationFlight{
			done:   make(chan struct{}),
			cancel: cancel,
		}
		s.translationInflight[key] = flight
		client := s.translationClient
		sem := s.translationSem
		diskCache := s.translationDiskCache
		s.mu.Unlock()

		result, runErr := s.executePageTranslation(ctx, sem, client, diskCache, slot, index, cfg, cfgKey, force)
		ctxErr := ctx.Err()
		cancel()

		s.mu.Lock()
		delete(s.translationInflight, key)
		flight.result = result
		flight.err = runErr
		if runErr == nil && ctxErr == nil && s.active != nil && s.active.generation == slot.generation {
			s.translationCache[key] = clonePageTranslation(result)
		}
		close(flight.done)
		s.mu.Unlock()

		if runErr != nil {
			return nil, runErr
		}
		return clonePageTranslation(result), nil
	}
}

// UpdatePageTranslationBubbles persists user-adjusted bubble positions/sizes in memory and disk cache.
func (s *ComicService) UpdatePageTranslationBubbles(index int, bubbles []TranslatedBubble) (*PageTranslation, error) {
	store, err := s.ensureTranslationStore()
	if err != nil {
		return nil, err
	}

	slot, err := s.acquireSourceLease()
	if err != nil {
		return nil, err
	}
	defer s.releaseSourceLease(slot)

	if index < 0 || index >= slot.source.PageCount() {
		return nil, errPageOutOfRange
	}
	desc := slot.source.PageDescriptor(index)
	mime := strings.ToLower(strings.TrimSpace(desc.Mime))
	if !strings.HasPrefix(mime, "image/") || mime == "image/gif" {
		return nil, errTranslationUnsupported
	}

	cfg := store.Get()
	cfgKey := translationConfigKey(cfg)
	key := translationCacheKey{
		generation: slot.generation,
		pageIndex:  index,
		configKey:  cfgKey,
	}

	sanitized := make([]TranslatedBubble, 0, len(bubbles))
	for _, b := range bubbles {
		w := b.Width
		h := b.Height
		if math.IsNaN(w) || math.IsInf(w, 0) {
			w = 0.025
		}
		if math.IsNaN(h) || math.IsInf(h, 0) {
			h = 0.025
		}
		w = math.Max(0.025, math.Min(1.0, w))
		h = math.Max(0.025, math.Min(1.0, h))
		x := b.X
		y := b.Y
		if math.IsNaN(x) || math.IsInf(x, 0) {
			x = 0
		}
		if math.IsNaN(y) || math.IsInf(y, 0) {
			y = 0
		}
		x = clamp01(math.Min(1.0-w, x))
		y = clamp01(math.Min(1.0-h, y))

		nb := b
		nb.X = x
		nb.Y = y
		nb.Width = w
		nb.Height = h
		sanitized = append(sanitized, nb)
	}

	defaultModel := cfg.Model
	if trModel := strings.TrimSpace(cfg.TranslationModel); trModel != "" && trModel != cfg.Model {
		defaultModel = cfg.Model + " -> " + trModel
	}

	var (
		imgHash string
		pageImg image.Image
	)
	if ps, streamErr := slot.source.StreamPage(index); streamErr == nil {
		if h, hashErr := hashPageStream(ps); hashErr == nil {
			imgHash = h
		}
		if decoded, decErr := s.decodeUpscalePage(slot, index, ps); decErr == nil && decoded != nil {
			pageImg = decoded
		}
	}

	refreshBubbleVisuals(pageImg, sanitized)

	s.mu.Lock()
	if s.active == nil || s.active.generation != slot.generation {
		s.mu.Unlock()
		return nil, errNoActiveComic
	}
	modelName := defaultModel
	if existing := s.translationCache[key]; existing != nil && existing.Model != "" {
		modelName = existing.Model
	}
	updated := &PageTranslation{
		PageIndex: index,
		Model:     modelName,
		Bubbles:   sanitized,
	}
	s.translationCache[key] = clonePageTranslation(updated)
	diskCache := s.translationDiskCache
	s.mu.Unlock()

	if diskCache != nil && imgHash != "" {
		diskKey := translationDiskKey(imgHash, cfgKey)
		_ = diskCache.Put(diskKey, updated)
	}

	return clonePageTranslation(updated), nil
}

func (s *ComicService) executePageTranslation(
	ctx context.Context,
	sem chan struct{},
	client *http.Client,
	diskCache *TranslationDiskCache,
	slot *sourceSlot,
	pageIndex int,
	cfg TranslationSettings,
	cfgKey string,
	force bool,
) (*PageTranslation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ps, err := slot.source.StreamPage(pageIndex)
	if err != nil {
		return nil, err
	}

	out, cacheHit, err := translateStreamWithDecoder(
		ctx,
		sem,
		client,
		diskCache,
		ps,
		pageIndex,
		cfg,
		cfgKey,
		force,
		func() (image.Image, error) {
			return s.decodeUpscalePage(slot, pageIndex, ps)
		},
	)
	if err == nil && cacheHit && out != nil && len(out.Bubbles) > 0 {
		if img, decErr := s.decodeUpscalePage(slot, pageIndex, ps); decErr == nil && img != nil {
			refreshBubbleVisuals(img, out.Bubbles)
		}
	}
	return out, err
}

// refreshBubbleVisuals recomputes background/text colors and glyph masks from img pixels while preserving each bubble's X/Y/Width/Height.
func refreshBubbleVisuals(img image.Image, bubbles []TranslatedBubble) {
	if img == nil || len(bubbles) == 0 {
		return
	}
	b := img.Bounds()
	imgW := float64(b.Dx())
	imgH := float64(b.Dy())
	if imgW <= 0 || imgH <= 0 {
		return
	}

	rects := make([]image.Rectangle, len(bubbles))
	for i, tb := range bubbles {
		px1 := b.Min.X + int(math.Floor(tb.X*imgW))
		py1 := b.Min.Y + int(math.Floor(tb.Y*imgH))
		px2 := b.Min.X + int(math.Ceil((tb.X+tb.Width)*imgW))
		py2 := b.Min.Y + int(math.Ceil((tb.Y+tb.Height)*imgH))
		rects[i] = image.Rect(px1, py1, px2, py2).Intersect(b)
	}

	peers := make([]image.Rectangle, 0, max(0, len(bubbles)-1))
	for i := range bubbles {
		r := rects[i]
		if r.Empty() {
			continue
		}
		peers = peers[:0]
		for j, pr := range rects {
			if j != i && !pr.Empty() {
				peers = append(peers, pr)
			}
		}
		nb := &bubbles[i]
		seg := AnalyzeBubbleRegionWithPeers(img, r, peers)
		if seg.Kind == BubbleKindSolid {
			if maskURL := EncodeTextMaskPNGDataURL(seg); maskURL != "" {
				nb.MaskX = clamp01(float64(seg.ROI.Min.X-b.Min.X) / imgW)
				nb.MaskY = clamp01(float64(seg.ROI.Min.Y-b.Min.Y) / imgH)
				nb.MaskWidth = clamp01(float64(seg.ROI.Dx()) / imgW)
				nb.MaskHeight = clamp01(float64(seg.ROI.Dy()) / imgH)
				nb.MaskDataURL = maskURL
				nb.BackgroundColor = seg.BgHex
				nb.TextColor = seg.FgHex
				continue
			}
		}
		nb.MaskX = 0
		nb.MaskY = 0
		nb.MaskWidth = 0
		nb.MaskHeight = 0
		nb.MaskDataURL = ""
		nb.BackgroundColor, nb.TextColor = sampleBubbleColors(img, r)
	}
}

func translateStreamWithDecoder(
	ctx context.Context,
	sem chan struct{},
	client *http.Client,
	diskCache *TranslationDiskCache,
	ps pageStream,
	pageIndex int,
	cfg TranslationSettings,
	cfgKey string,
	force bool,
	decodeFn func() (image.Image, error),
) (*PageTranslation, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	var diskKey string
	if diskCache != nil {
		if imgHash, hashErr := hashPageStream(ps); hashErr == nil && imgHash != "" {
			diskKey = translationDiskKey(imgHash, cfgKey)
			if !force {
				if cached, ok := diskCache.Get(diskKey, pageIndex); ok {
					return cached, true, nil
				}
			}
		}
	}

	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	img, err := decodeFn()
	if err != nil {
		return nil, false, err
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	jpegBytes, crop, origBounds, err := prepareTranslationImage(img)
	if err != nil {
		return nil, false, err
	}

	trModel := strings.TrimSpace(cfg.TranslationModel)
	if trModel == "" {
		trModel = cfg.Model
	}

	var (
		bubbles   []TranslatedBubble
		usedModel string
	)
	if trModel == cfg.Model {
		bubbles, err = runWithParseRetry(ctx, translationParseRetryCount, func() ([]TranslatedBubble, error) {
			rawContent, callErr := callTranslationVLM(ctx, client, cfg, jpegBytes)
			if callErr != nil {
				return nil, callErr
			}
			parsed, parseErr := parseVLMTranslationResponse(rawContent, img, crop, origBounds)
			if parseErr != nil {
				return nil, translationParseError{err: parseErr}
			}
			return parsed, nil
		})
		if err != nil {
			return nil, false, err
		}
		usedModel = cfg.Model
	} else {
		detected, ocrErr := runWithParseRetry(ctx, translationParseRetryCount, func() ([]TranslatedBubble, error) {
			rawOCR, callErr := callDetectionOCRVLM(ctx, client, cfg, jpegBytes)
			if callErr != nil {
				return nil, callErr
			}
			parsed, parseErr := parseVLMDetectionResponse(rawOCR, img, crop, origBounds)
			if parseErr != nil {
				return nil, translationParseError{err: parseErr}
			}
			return parsed, nil
		})
		if ocrErr != nil {
			return nil, false, ocrErr
		}
		if len(detected) > 0 {
			translatedTexts, trErr := runWithParseRetry(ctx, translationParseRetryCount, func() ([]string, error) {
				rawTr, callErr := callTextTranslationLLM(ctx, client, cfg, trModel, detected)
				if callErr != nil {
					return nil, callErr
				}
				parsed, parseErr := parseTextTranslationResponse(rawTr, len(detected))
				if parseErr != nil {
					return nil, translationParseError{err: parseErr}
				}
				return parsed, nil
			})
			if trErr != nil {
				return nil, false, trErr
			}
			bubbles = make([]TranslatedBubble, 0, len(detected))
			for i, b := range detected {
				tr := ""
				if i < len(translatedTexts) {
					tr = strings.TrimSpace(translatedTexts[i])
				}
				if tr == "" {
					continue
				}
				b.Translation = tr
				bubbles = append(bubbles, b)
			}
		} else {
			bubbles = detected
		}
		usedModel = cfg.Model + " -> " + trModel
	}

	out := &PageTranslation{
		PageIndex: pageIndex,
		Model:     usedModel,
		Bubbles:   bubbles,
	}
	if diskCache != nil && diskKey != "" && ctx.Err() == nil {
		_ = diskCache.Put(diskKey, out)
	}
	return out, false, nil
}

func colorDelta(a, b color.NRGBA) int {
	dr := int(a.R) - int(b.R)
	if dr < 0 {
		dr = -dr
	}
	dg := int(a.G) - int(b.G)
	if dg < 0 {
		dg = -dg
	}
	db := int(a.B) - int(b.B)
	if db < 0 {
		db = -db
	}
	m := dr
	if dg > m {
		m = dg
	}
	if db > m {
		m = db
	}
	return m
}

func nrgbaAt(img image.Image, x, y int) color.NRGBA {
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

// detectContentBounds trims uniform outer margins (e.g., square white padding on manga scans)
// so VLM localization and OCR focus on the actual manga panel area.
func detectContentBounds(img image.Image) image.Rectangle {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w < 16 || h < 16 {
		return bounds
	}

	c0 := nrgbaAt(img, bounds.Min.X, bounds.Min.Y)
	corners := [3]color.NRGBA{
		nrgbaAt(img, bounds.Max.X-1, bounds.Min.Y),
		nrgbaAt(img, bounds.Min.X, bounds.Max.Y-1),
		nrgbaAt(img, bounds.Max.X-1, bounds.Max.Y-1),
	}
	for _, c := range corners {
		if colorDelta(c0, c) > marginColorTolerance {
			return bounds
		}
	}

	// Scan rows and columns with coarse stride first on very large pages? No, direct scan is fast enough for decoded pages,
	// and stepping by 1 guarantees thin panel borders aren't missed.
	minX, minY := bounds.Max.X, bounds.Max.Y
	maxX, maxY := bounds.Min.X-1, bounds.Min.Y-1

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if colorDelta(c0, nrgbaAt(img, x, y)) > marginColorTolerance {
				if x < minX {
					minX = x
				}
				if y < minY {
					minY = y
				}
				if x > maxX {
					maxX = x
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}

	if maxX < minX || maxY < minY {
		return bounds
	}

	pad := 2
	crop := image.Rect(
		max(bounds.Min.X, minX-pad),
		max(bounds.Min.Y, minY-pad),
		min(bounds.Max.X, maxX+1+pad),
		min(bounds.Max.Y, maxY+1+pad),
	)
	if crop.Dx()*100 < w*35 || crop.Dy()*100 < h*35 {
		return bounds
	}
	return crop
}

func prepareTranslationImage(img image.Image) ([]byte, image.Rectangle, image.Rectangle, error) {
	origBounds := img.Bounds()
	if origBounds.Empty() {
		return nil, image.Rectangle{}, origBounds, errors.New("empty image")
	}
	crop := detectContentBounds(img)
	cw, ch := crop.Dx(), crop.Dy()
	longSide := max(cw, ch)

	scale := 1.0
	if longSide < translationMinLongSide {
		scale = min(translationMaxUpscaleFactor, float64(translationMinLongSide)/float64(longSide))
	} else if longSide > translationMaxLongSide {
		scale = float64(translationMaxLongSide) / float64(longSide)
	}

	dstW := max(1, int(math.Round(float64(cw)*scale)))
	dstH := max(1, int(math.Round(float64(ch)*scale)))

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, xdraw.Src, nil)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 88}); err != nil {
		return nil, image.Rectangle{}, origBounds, fmt.Errorf("encode translation JPEG: %w", err)
	}
	return buf.Bytes(), crop, origBounds, nil
}

// sampleBubbleColors estimates the dominant speech-bubble fill color and contrasting text color.
func sampleBubbleColors(img image.Image, rect image.Rectangle) (string, string) {
	r := rect.Intersect(img.Bounds())
	if r.Empty() {
		return "#ffffff", "#111111"
	}

	type rgbSample struct {
		r, g, b uint8
		lum     float64
	}
	samples := make([]rgbSample, 0, 196)

	addSample := func(x, y int) {
		c := nrgbaAt(img, x, y)
		lum := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
		samples = append(samples, rgbSample{r: c.R, g: c.G, b: c.B, lum: lum})
	}

	w, h := r.Dx(), r.Dy()
	const grid = 12
	for gy := 0; gy < grid; gy++ {
		y := r.Min.Y + ((gy*2+1)*h)/(grid*2)
		if y >= r.Max.Y {
			y = r.Max.Y - 1
		}
		for gx := 0; gx < grid; gx++ {
			x := r.Min.X + ((gx*2+1)*w)/(grid*2)
			if x >= r.Max.X {
				x = r.Max.X - 1
			}
			// Prefer the outer 22% border band plus a sparse interior grid so dense text doesn't dominate.
			inBorder := gx <= 1 || gx >= grid-2 || gy <= 1 || gy >= grid-2
			if inBorder || (gx%2 == 0 && gy%2 == 0) {
				addSample(x, y)
			}
		}
	}

	if len(samples) == 0 {
		return "#ffffff", "#111111"
	}

	sort.Slice(samples, func(i, j int) bool {
		return samples[i].lum < samples[j].lum
	})

	lightCount := 0
	for _, s := range samples {
		if s.lum >= 140 {
			lightCount++
		}
	}

	var subset []rgbSample
	fgHex := "#111111"
	if lightCount*100 >= len(samples)*45 {
		subset = samples[len(samples)/2:]
		fgHex = "#111111"
	} else {
		half := max(1, len(samples)/2)
		subset = samples[:half]
		fgHex = "#f7f7f7"
	}

	rs := make([]uint8, len(subset))
	gs := make([]uint8, len(subset))
	bs := make([]uint8, len(subset))
	for i, s := range subset {
		rs[i] = s.r
		gs[i] = s.g
		bs[i] = s.b
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i] < rs[j] })
	sort.Slice(gs, func(i, j int) bool { return gs[i] < gs[j] })
	sort.Slice(bs, func(i, j int) bool { return bs[i] < bs[j] })
	mid := len(subset) / 2
	bgHex := fmt.Sprintf("#%02x%02x%02x", rs[mid], gs[mid], bs[mid])
	return bgHex, fgHex
}

// Generic schema/request helpers for single-pass VLM, Stage-1 OCR, and Stage-2 text translation.
type vlmIntArraySchema struct {
	Type     string            `json:"type"`
	Items    vlmPrimitiveField `json:"items"`
	MinItems int               `json:"minItems"`
	MaxItems int               `json:"maxItems"`
}

type vlmPrimitiveField struct {
	Type string `json:"type"`
}

type vlmBubbleSchemaProps struct {
	BBox2D      vlmIntArraySchema `json:"bbox_2d"`
	Source      vlmPrimitiveField `json:"source"`
	Translation vlmPrimitiveField `json:"translation"`
}

type vlmOCRSchemaProps struct {
	BBox2D vlmIntArraySchema `json:"bbox_2d"`
	Source vlmPrimitiveField `json:"source"`
}

type vlmTextTranslationItemProps struct {
	ID          vlmPrimitiveField `json:"id"`
	Translation vlmPrimitiveField `json:"translation"`
}

type vlmBubbleItemSchema struct {
	Type                 string   `json:"type"`
	Properties           any      `json:"properties"`
	Required             []string `json:"required"`
	AdditionalProperties bool     `json:"additionalProperties"`
}

type vlmBubblesPropSchema struct {
	Type  string              `json:"type"`
	Items vlmBubbleItemSchema `json:"items"`
}

type vlmRootProps struct {
	Bubbles *vlmBubblesPropSchema `json:"bubbles,omitempty"`
}

type vlmTextTranslationRootProps struct {
	Translations *vlmBubblesPropSchema `json:"translations,omitempty"`
}

type vlmRootSchema struct {
	Type                 string   `json:"type"`
	Properties           any      `json:"properties"`
	Required             []string `json:"required"`
	AdditionalProperties bool     `json:"additionalProperties"`
}

type vlmJSONSchemaWrapper struct {
	Name   string        `json:"name"`
	Strict bool          `json:"strict"`
	Schema vlmRootSchema `json:"schema"`
}

type vlmResponseFormat struct {
	Type       string               `json:"type"`
	JSONSchema vlmJSONSchemaWrapper `json:"json_schema"`
}

type vlmImageURL struct {
	URL string `json:"url"`
}

type vlmContentPart struct {
	Type     string       `json:"type"`
	ImageURL *vlmImageURL `json:"image_url,omitempty"`
	Text     string       `json:"text,omitempty"`
}

type vlmMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type vlmChatRequest struct {
	Model           string             `json:"model"`
	Temperature     float64            `json:"temperature"`
	MaxTokens       int                `json:"max_tokens,omitempty"`
	ReasoningEffort string             `json:"reasoning_effort,omitempty"`
	ResponseFormat  *vlmResponseFormat `json:"response_format,omitempty"`
	Messages        []vlmMessage       `json:"messages"`
}

type translationParseError struct {
	err error
}

func (e translationParseError) Error() string { return e.err.Error() }
func (e translationParseError) Unwrap() error { return e.err }

func runWithParseRetry[T any](ctx context.Context, maxAttempts int, fn func() (T, error)) (T, error) {
	var zero T
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		res, err := fn()
		if err == nil {
			return res, nil
		}
		var parseErr translationParseError
		if !errors.As(err, &parseErr) || ctx.Err() != nil {
			return zero, err
		}
		lastErr = err
	}
	return zero, lastErr
}

func bboxIntArraySchema() vlmIntArraySchema {
	return vlmIntArraySchema{
		Type:     "array",
		Items:    vlmPrimitiveField{Type: "integer"},
		MinItems: 4,
		MaxItems: 4,
	}
}

func buildTranslationSchema() *vlmResponseFormat {
	return &vlmResponseFormat{
		Type: "json_schema",
		JSONSchema: vlmJSONSchemaWrapper{
			Name:   "manga_translation",
			Strict: true,
			Schema: vlmRootSchema{
				Type: "object",
				Properties: vlmRootProps{
					Bubbles: &vlmBubblesPropSchema{
						Type: "array",
						Items: vlmBubbleItemSchema{
							Type: "object",
							Properties: vlmBubbleSchemaProps{
								BBox2D:      bboxIntArraySchema(),
								Source:      vlmPrimitiveField{Type: "string"},
								Translation: vlmPrimitiveField{Type: "string"},
							},
							Required:             []string{"bbox_2d", "source", "translation"},
							AdditionalProperties: false,
						},
					},
				},
				Required:             []string{"bubbles"},
				AdditionalProperties: false,
			},
		},
	}
}

func buildDetectionOCRSchema() *vlmResponseFormat {
	return &vlmResponseFormat{
		Type: "json_schema",
		JSONSchema: vlmJSONSchemaWrapper{
			Name:   "manga_ocr_bubbles",
			Strict: true,
			Schema: vlmRootSchema{
				Type: "object",
				Properties: vlmRootProps{
					Bubbles: &vlmBubblesPropSchema{
						Type: "array",
						Items: vlmBubbleItemSchema{
							Type: "object",
							Properties: vlmOCRSchemaProps{
								BBox2D: bboxIntArraySchema(),
								Source: vlmPrimitiveField{Type: "string"},
							},
							Required:             []string{"bbox_2d", "source"},
							AdditionalProperties: false,
						},
					},
				},
				Required:             []string{"bubbles"},
				AdditionalProperties: false,
			},
		},
	}
}

func buildTextTranslationSchema() *vlmResponseFormat {
	return &vlmResponseFormat{
		Type: "json_schema",
		JSONSchema: vlmJSONSchemaWrapper{
			Name:   "manga_text_translation",
			Strict: true,
			Schema: vlmRootSchema{
				Type: "object",
				Properties: vlmTextTranslationRootProps{
					Translations: &vlmBubblesPropSchema{
						Type: "array",
						Items: vlmBubbleItemSchema{
							Type: "object",
							Properties: vlmTextTranslationItemProps{
								ID:          vlmPrimitiveField{Type: "integer"},
								Translation: vlmPrimitiveField{Type: "string"},
							},
							Required:             []string{"id", "translation"},
							AdditionalProperties: false,
						},
					},
				},
				Required:             []string{"translations"},
				AdditionalProperties: false,
			},
		},
	}
}

func isKoreanTargetLanguage(lang string) bool {
	lower := strings.ToLower(strings.TrimSpace(lang))
	return lower == "korean" || lower == "ko" || strings.TrimSpace(lang) == "한국어"
}

func buildTranslationPrompts(targetLanguage string) (string, string) {
	lang := strings.TrimSpace(targetLanguage)
	if lang == "" {
		lang = defaultTranslationTargetLanguage
	}
	sys := fmt.Sprintf(
		"You are a professional manga speech-bubble localizer, OCR reader, and %s translator. Output ONLY valid JSON matching the schema.",
		lang,
	)
	if isKoreanTargetLanguage(lang) {
		sys += " Write every translation strictly in natural Korean Hangul only — never output Chinese characters (hanzi) or Japanese kana/kanji in the translation field."
	}

	user := fmt.Sprintf(
		"Locate every dialogue speech bubble and narration text box in this manga page (skip sound effects/SFX and page titles/headers). "+
			"Group all text lines inside a single bubble lobe into ONE entry; if two bubble lobes are joined, either cover the full bubble or emit one entry per lobe so no text is left uncovered. "+
			"For each entry return: bbox_2d ([x1,y1,x2,y2] in 0..1000 coordinates tightly enclosing the text area inside the bubble), "+
			"source (exact original dialogue, ignoring small furigana), translation (natural %s manga dialogue).",
		lang,
	)
	return sys, user
}

func buildDetectionOCRPrompts() (string, string) {
	sys := "You are a professional manga speech-bubble detector and OCR reader. Output ONLY valid JSON matching the schema."
	user := "Locate every dialogue speech bubble and narration text box in this manga page (skip sound effects/SFX and page titles/headers). " +
		"Group all text lines inside a single bubble lobe into ONE entry; if two bubble lobes are joined, either cover the full bubble or emit one entry per lobe so no text is left uncovered. " +
		"For each entry return: bbox_2d ([x1,y1,x2,y2] in 0..1000 coordinates tightly enclosing the text area inside the bubble), " +
		"source (exact original dialogue text, ignoring small furigana)."
	return sys, user
}

func buildTextTranslationPrompts(targetLanguage string, bubbles []TranslatedBubble) (string, string) {
	lang := strings.TrimSpace(targetLanguage)
	if lang == "" {
		lang = defaultTranslationTargetLanguage
	}
	sys := fmt.Sprintf(
		"You are a professional manga dialogue %s translator. Translate each extracted speech-bubble line using the other bubbles on the same page for context, keeping speaker tone and pronouns consistent. Output ONLY valid JSON matching the schema.",
		lang,
	)
	if isKoreanTargetLanguage(lang) {
		sys += " Write every translation strictly in natural Korean Hangul only — never output Chinese characters (hanzi) or Japanese kana/kanji in the translation field."
	}

	type trInputItem struct {
		ID     int    `json:"id"`
		Source string `json:"source"`
	}
	items := make([]trInputItem, len(bubbles))
	for i, b := range bubbles {
		items[i] = trInputItem{
			ID:     i,
			Source: b.Source,
		}
	}
	encoded, _ := json.Marshal(items)
	user := fmt.Sprintf(
		"Translate each speech-bubble line (0-based id matching the input array) into natural %s manga dialogue. "+
			"Return every item with its id and translation:\n%s",
		lang,
		string(encoded),
	)
	return sys, user
}

func callOpenAIChatWithFallback(
	ctx context.Context,
	client *http.Client,
	cfg TranslationSettings,
	model string,
	messages []vlmMessage,
	responseFormat *vlmResponseFormat,
) (string, error) {
	reasoningEffort := ""
	if cfg.ReasoningMode == "none" {
		reasoningEffort = "none"
	}

	reqPayload := vlmChatRequest{
		Model:           model,
		Temperature:     0.2,
		ReasoningEffort: reasoningEffort,
		ResponseFormat:  responseFormat,
		Messages:        messages,
	}

	content, statusCode, bodyText, err := postChatCompletions(ctx, client, cfg, reqPayload)
	if err == nil {
		return content, nil
	}

	// Retry once without strict schema/reasoning_effort when an OpenAI-compatible server rejects those optional fields.
	lowerBody := strings.ToLower(bodyText)
	if statusCode == http.StatusBadRequest && (strings.Contains(lowerBody, "response_format") ||
		strings.Contains(lowerBody, "json_schema") ||
		strings.Contains(lowerBody, "reasoning_effort")) {
		reqPayload.ResponseFormat = nil
		reqPayload.ReasoningEffort = ""
		content2, _, _, err2 := postChatCompletions(ctx, client, cfg, reqPayload)
		if err2 == nil {
			return content2, nil
		}
		return "", err2
	}
	return "", err
}

func callTranslationVLM(ctx context.Context, client *http.Client, cfg TranslationSettings, jpegBytes []byte) (string, error) {
	sysPrompt, userPrompt := buildTranslationPrompts(cfg.TargetLanguage)
	dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBytes)
	messages := []vlmMessage{
		{Role: "system", Content: sysPrompt},
		{
			Role: "user",
			Content: []vlmContentPart{
				{Type: "image_url", ImageURL: &vlmImageURL{URL: dataURL}},
				{Type: "text", Text: userPrompt},
			},
		},
	}
	return callOpenAIChatWithFallback(ctx, client, cfg, cfg.Model, messages, buildTranslationSchema())
}

func callDetectionOCRVLM(ctx context.Context, client *http.Client, cfg TranslationSettings, jpegBytes []byte) (string, error) {
	sysPrompt, userPrompt := buildDetectionOCRPrompts()
	dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegBytes)
	messages := []vlmMessage{
		{Role: "system", Content: sysPrompt},
		{
			Role: "user",
			Content: []vlmContentPart{
				{Type: "image_url", ImageURL: &vlmImageURL{URL: dataURL}},
				{Type: "text", Text: userPrompt},
			},
		},
	}
	return callOpenAIChatWithFallback(ctx, client, cfg, cfg.Model, messages, buildDetectionOCRSchema())
}

func callTextTranslationLLM(ctx context.Context, client *http.Client, cfg TranslationSettings, model string, bubbles []TranslatedBubble) (string, error) {
	sysPrompt, userPrompt := buildTextTranslationPrompts(cfg.TargetLanguage, bubbles)
	messages := []vlmMessage{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: userPrompt},
	}
	return callOpenAIChatWithFallback(ctx, client, cfg, model, messages, buildTextTranslationSchema())
}

func postChatCompletions(
	ctx context.Context,
	client *http.Client,
	cfg TranslationSettings,
	payload vlmChatRequest,
) (string, int, string, error) {
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return "", 0, "", fmt.Errorf("marshal translation request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.Endpoint+"/chat/completions", bytes.NewReader(rawReq))
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, "", fmt.Errorf("translation request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, translationMaxResponseBytes))
	if err != nil {
		return "", resp.StatusCode, "", fmt.Errorf("read translation response: %w", err)
	}
	bodyText := string(body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", resp.StatusCode, bodyText, fmt.Errorf("translation endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(bodyText))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", resp.StatusCode, bodyText, fmt.Errorf("decode translation response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", resp.StatusCode, bodyText, errors.New("translation response contained no choices")
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		return "", resp.StatusCode, bodyText, errors.New("translation response content was empty")
	}
	return content, resp.StatusCode, bodyText, nil
}

var (
	thinkTagRe   = regexp.MustCompile(`(?is)<think>.*?</think>`)
	fenceStartRe = regexp.MustCompile(`(?s)^` + "```" + `(?:json)?\s*`)
	fenceEndRe   = regexp.MustCompile(`(?s)\s*` + "```" + `$`)
)

type rawVLMBubble struct {
	BBox2D      []float64 `json:"bbox_2d"`
	BBox        []float64 `json:"bbox"`
	Source      string    `json:"source"`
	TextContent string    `json:"text_content"`
	Translation string    `json:"translation"`
	Korean      string    `json:"korean"`
}

func cleanVLMJSONContent(raw string) string {
	s := thinkTagRe.ReplaceAllString(raw, "")
	s = strings.TrimSpace(s)
	s = fenceStartRe.ReplaceAllString(s, "")
	s = fenceEndRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		if idx := strings.IndexAny(s, "{["); idx >= 0 {
			s = s[idx:]
		}
	}
	return strings.TrimSpace(s)
}

func parseRawBubbleList(rawContent string) ([]rawVLMBubble, error) {
	cleaned := cleanVLMJSONContent(rawContent)
	if cleaned == "" {
		return nil, errors.New("empty translation JSON")
	}

	var wrapper struct {
		Bubbles []rawVLMBubble `json:"bubbles"`
	}
	if err := json.Unmarshal([]byte(cleaned), &wrapper); err == nil && wrapper.Bubbles != nil {
		return wrapper.Bubbles, nil
	}
	var arr []rawVLMBubble
	if err2 := json.Unmarshal([]byte(cleaned), &arr); err2 != nil {
		return nil, fmt.Errorf("parse translation JSON: %w", err2)
	}
	return arr, nil
}

func mapRawBubblesToNormalized(
	items []rawVLMBubble,
	origImg image.Image,
	crop image.Rectangle,
	origBounds image.Rectangle,
	requireTranslation bool,
) ([]TranslatedBubble, error) {
	origW := float64(origBounds.Dx())
	origH := float64(origBounds.Dy())
	cropW := float64(crop.Dx())
	cropH := float64(crop.Dy())
	if origW <= 0 || origH <= 0 || cropW <= 0 || cropH <= 0 {
		return nil, errors.New("invalid image dimensions for translation mapping")
	}

	type rawCandidate struct {
		source      string
		translation string
		xyxyRect    image.Rectangle
		yxyxRect    image.Rectangle
	}

	makePixelRect := func(x1, y1, x2, y2 float64) image.Rectangle {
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

	rectToNormalized := func(r image.Rectangle) (float64, float64, float64, float64) {
		nx1 := clamp01(float64(r.Min.X-origBounds.Min.X) / origW)
		ny1 := clamp01(float64(r.Min.Y-origBounds.Min.Y) / origH)
		nx2 := clamp01(float64(r.Max.X-origBounds.Min.X) / origW)
		ny2 := clamp01(float64(r.Max.Y-origBounds.Min.Y) / origH)
		return nx1, ny1, nx2 - nx1, ny2 - ny1
	}

	candidates := make([]rawCandidate, 0, len(items))
	xyxyRects := make([]image.Rectangle, 0, len(items))
	yxyxRects := make([]image.Rectangle, 0, len(items))

	for _, it := range items {
		coords := it.BBox2D
		if len(coords) != 4 {
			coords = it.BBox
		}
		if len(coords) != 4 {
			continue
		}
		translation := strings.TrimSpace(it.Translation)
		if translation == "" {
			translation = strings.TrimSpace(it.Korean)
		}
		source := strings.TrimSpace(it.Source)
		if source == "" {
			source = strings.TrimSpace(it.TextContent)
		}
		if requireTranslation {
			if translation == "" {
				continue
			}
		} else if source == "" {
			continue
		}

		a0, a1, a2, a3 := coords[0], coords[1], coords[2], coords[3]
		rXYXY := makePixelRect(a0, a1, a2, a3)
		_, _, nw, nh := rectToNormalized(rXYXY)
		if nw < 0.005 || nh < 0.005 {
			// Check whether yxyx would pass minimum size too before dropping.
			rYXYX := makePixelRect(a1, a0, a3, a2)
			_, _, yw, yh := rectToNormalized(rYXYX)
			if yw < 0.005 || yh < 0.005 {
				continue
			}
		}
		rYXYX := makePixelRect(a1, a0, a3, a2)
		candidates = append(candidates, rawCandidate{
			source:      source,
			translation: translation,
			xyxyRect:    rXYXY,
			yxyxRect:    rYXYX,
		})
		xyxyRects = append(xyxyRects, rXYXY)
		yxyxRects = append(yxyxRects, rYXYX)
	}

	var (
		useYXYX  bool
		segments []BubbleSegmentResult
	)
	if origImg != nil && len(candidates) > 0 {
		useYXYX, _, _, _ = SelectBestBBoxOrder(origImg, xyxyRects, yxyxRects)
		chosenRects := xyxyRects
		if useYXYX {
			chosenRects = yxyxRects
		}
		segments = make([]BubbleSegmentResult, len(chosenRects))
		peers := make([]image.Rectangle, 0, max(0, len(chosenRects)-1))
		for i, r := range chosenRects {
			peers = peers[:0]
			for j, pr := range chosenRects {
				if j != i {
					peers = append(peers, pr)
				}
			}
			segments[i] = AnalyzeBubbleRegionWithPeers(origImg, r, peers)
		}
	}

	out := make([]TranslatedBubble, 0, len(candidates))
	for i, cand := range candidates {
		chosenRect := cand.xyxyRect
		if useYXYX {
			chosenRect = cand.yxyxRect
		}
		nx, ny, nw, nh := rectToNormalized(chosenRect)
		if nw < 0.005 || nh < 0.005 {
			continue
		}

		tb := TranslatedBubble{
			X:           nx,
			Y:           ny,
			Width:       nw,
			Height:      nh,
			Source:      cand.source,
			Translation: cand.translation,
		}

		if origImg != nil && i < len(segments) && segments[i].Kind == BubbleKindSolid {
			seg := segments[i]
			if maskURL := EncodeTextMaskPNGDataURL(seg); maskURL != "" {
				placeRect := seg.PlacementRect
				if placeRect.Empty() {
					placeRect = seg.InscribedRect
				}
				ix, iy, iw, ih := rectToNormalized(placeRect)
				if iw >= 0.005 && ih >= 0.005 {
					tb.X = ix
					tb.Y = iy
					tb.Width = iw
					tb.Height = ih
				}
				mx, my, mw, mh := rectToNormalized(seg.ROI)
				tb.MaskX = mx
				tb.MaskY = my
				tb.MaskWidth = mw
				tb.MaskHeight = mh
				tb.MaskDataURL = maskURL
				tb.BackgroundColor = seg.BgHex
				tb.TextColor = seg.FgHex
				out = append(out, tb)
				continue
			}
		}

		if origImg != nil {
			tb.BackgroundColor, tb.TextColor = sampleBubbleColors(origImg, chosenRect)
		} else {
			tb.BackgroundColor, tb.TextColor = "#ffffff", "#111111"
		}
		out = append(out, tb)
	}
	ResolveBubbleOverlaps(out)
	return out, nil
}

func parseVLMTranslationResponse(
	rawContent string,
	origImg image.Image,
	crop image.Rectangle,
	origBounds image.Rectangle,
) ([]TranslatedBubble, error) {
	items, err := parseRawBubbleList(rawContent)
	if err != nil {
		return nil, err
	}
	return mapRawBubblesToNormalized(items, origImg, crop, origBounds, true)
}

func parseVLMDetectionResponse(
	rawContent string,
	origImg image.Image,
	crop image.Rectangle,
	origBounds image.Rectangle,
) ([]TranslatedBubble, error) {
	items, err := parseRawBubbleList(rawContent)
	if err != nil {
		return nil, err
	}
	return mapRawBubblesToNormalized(items, origImg, crop, origBounds, false)
}

func parseTextTranslationResponse(rawContent string, expectedCount int) ([]string, error) {
	cleaned := cleanVLMJSONContent(rawContent)
	if cleaned == "" {
		return nil, errors.New("empty text translation JSON")
	}

	type rawTextItem struct {
		ID          *int   `json:"id"`
		Translation string `json:"translation"`
		Korean      string `json:"korean"`
	}

	var items []rawTextItem
	var wrapper struct {
		Translations []rawTextItem `json:"translations"`
		Bubbles      []rawTextItem `json:"bubbles"`
	}
	if err := json.Unmarshal([]byte(cleaned), &wrapper); err == nil && wrapper.Translations != nil {
		items = wrapper.Translations
	} else if err == nil && wrapper.Bubbles != nil {
		items = wrapper.Bubbles
	} else if err2 := json.Unmarshal([]byte(cleaned), &items); err2 != nil {
		var strs []string
		if err3 := json.Unmarshal([]byte(cleaned), &strs); err3 != nil {
			return nil, fmt.Errorf("parse text translation JSON: %w", err2)
		}
		out := make([]string, expectedCount)
		for i := 0; i < expectedCount && i < len(strs); i++ {
			out[i] = strings.TrimSpace(strs[i])
		}
		return out, nil
	}

	out := make([]string, expectedCount)
	for pos, it := range items {
		tr := strings.TrimSpace(it.Translation)
		if tr == "" {
			tr = strings.TrimSpace(it.Korean)
		}
		idx := pos
		if it.ID != nil {
			idx = *it.ID
		}
		if idx >= 0 && idx < expectedCount {
			out[idx] = tr
		}
	}
	return out, nil
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
