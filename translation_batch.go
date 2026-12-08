package main

import (
	"context"
	"errors"
	"image"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const translationBatchEventName = "translation-batch-progress"

// BatchQueueItem describes a pending archive queued for background translation.
type BatchQueueItem struct {
	Path  string `json:"path"`
	Title string `json:"title"`
}

// BatchTranslationStatus reports the current or most recent archive batch translation queue state.
type BatchTranslationStatus struct {
	JobID         uint64           `json:"jobId"`
	Running       bool             `json:"running"`
	Archive       string           `json:"archive"`
	Title         string           `json:"title"`
	Total         int              `json:"total"`
	Completed     int              `json:"completed"`
	CachedHits    int              `json:"cachedHits"`
	Translated    int              `json:"translated"`
	Skipped       int              `json:"skipped"`
	Failed        int              `json:"failed"`
	Canceled      bool             `json:"canceled"`
	LastError     string           `json:"lastError,omitempty"`
	Queue         []BatchQueueItem `json:"queue,omitempty"`
	CompletedJobs int              `json:"completedJobs"`
	TotalJobs     int              `json:"totalJobs"`
}

func cloneBatchQueue(items []BatchQueueItem) []BatchQueueItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]BatchQueueItem, len(items))
	copy(out, items)
	return out
}

func cloneBatchStatus(st BatchTranslationStatus) BatchTranslationStatus {
	st.Queue = cloneBatchQueue(st.Queue)
	return st
}

// StartArchiveTranslationDialog prompts for one or more comic archives and enqueues them for background translation.
func (s *ComicService) StartArchiveTranslationDialog() (*BatchTranslationStatus, error) {
	app := application.Get()
	if app == nil {
		return nil, errors.New("application not ready")
	}
	paths, err := app.Dialog.OpenFile().
		SetTitle("Translate comic archives").
		CanChooseFiles(true).
		CanChooseDirectories(false).
		AddFilter("Comic archives", "*.cbz;*.zip;*.cbr;*.rar;*.cb7;*.7z").
		PromptForMultipleSelection()
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, nil
	}
	return s.EnqueueArchiveTranslations(paths)
}

// StartActiveComicTranslation enqueues the currently opened comic for background batch translation.
func (s *ComicService) StartActiveComicTranslation() (*BatchTranslationStatus, error) {
	s.mu.Lock()
	var activePath string
	if s.active != nil && s.active.source != nil {
		activePath = s.active.source.Path()
	}
	s.mu.Unlock()
	if strings.TrimSpace(activePath) == "" {
		return nil, errNoActiveComic
	}
	return s.EnqueueArchiveTranslations([]string{activePath})
}

// StartArchiveTranslation enqueues one archive or folder for background batch translation and caching.
func (s *ComicService) StartArchiveTranslation(path string) (*BatchTranslationStatus, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("path is required")
	}
	return s.EnqueueArchiveTranslations([]string{trimmed})
}

// EnqueueArchiveTranslations validates and appends one or more archives/folders onto the FIFO translation queue.
func (s *ComicService) EnqueueArchiveTranslations(paths []string) (*BatchTranslationStatus, error) {
	store, err := s.ensureTranslationStore()
	if err != nil {
		return nil, err
	}
	cfg := store.Get()
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, errors.New("translation endpoint URL is required")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, errors.New("translation model is required")
	}

	seen := make(map[string]struct{}, len(paths))
	items := make([]BatchQueueItem, 0, len(paths))
	var firstSrc pageSource
	cleanupFirstSrc := func() {
		if firstSrc != nil {
			_ = firstSrc.Close()
			firstSrc = nil
		}
	}

	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		canonical, err := canonicalizePath(trimmed)
		if err != nil {
			cleanupFirstSrc()
			return nil, err
		}
		src, err := openPageSource(canonical)
		if err != nil {
			cleanupFirstSrc()
			return nil, userFacingOpenError(err)
		}
		resolvedPath := src.Path()
		if _, dup := seen[resolvedPath]; dup {
			_ = src.Close()
			continue
		}
		seen[resolvedPath] = struct{}{}
		items = append(items, BatchQueueItem{
			Path:  resolvedPath,
			Title: src.Title(),
		})
		if firstSrc == nil {
			firstSrc = src
		} else {
			_ = src.Close()
		}
	}

	if len(items) == 0 {
		cleanupFirstSrc()
		return nil, errors.New("path is required")
	}

	s.mu.Lock()
	initTranslationState(s)
	client := s.translationClient
	sem := s.translationSem
	diskCache := s.translationDiskCache
	s.mu.Unlock()

	for {
		s.batchMu.Lock()
		if s.batchDone != nil && !s.batchStatus.Running {
			prevDone := s.batchDone
			s.batchMu.Unlock()
			<-prevDone
			continue
		}

		if s.batchDone != nil && s.batchStatus.Running {
			cleanupFirstSrc()

			existing := make(map[string]struct{}, 1+len(s.batchQueue))
			if s.batchStatus.Archive != "" {
				existing[s.batchStatus.Archive] = struct{}{}
			}
			for _, q := range s.batchQueue {
				existing[q.Path] = struct{}{}
			}
			addedCount := 0
			for _, item := range items {
				if _, ok := existing[item.Path]; ok {
					continue
				}
				existing[item.Path] = struct{}{}
				s.batchQueue = append(s.batchQueue, item)
				addedCount++
			}
			if addedCount > 0 {
				s.batchStatus.TotalJobs += addedCount
				s.batchStatus.Queue = cloneBatchQueue(s.batchQueue)
			}
			stCopy := cloneBatchStatus(s.batchStatus)
			s.batchMu.Unlock()

			if addedCount > 0 {
				emitBatchTranslationProgress(stCopy)
			}
			return &stCopy, nil
		}

		s.batchNextID++
		jobID := s.batchNextID
		workerCtx, workerCancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		first := items[0]
		remaining := items[1:]
		s.batchQueue = cloneBatchQueue(remaining)
		st := BatchTranslationStatus{
			JobID:         jobID,
			Running:       true,
			Archive:       first.Path,
			Title:         first.Title,
			Total:         firstSrc.PageCount(),
			Queue:         cloneBatchQueue(s.batchQueue),
			CompletedJobs: 0,
			TotalJobs:     1 + len(remaining),
		}
		s.batchStatus = cloneBatchStatus(st)
		s.batchWorkerCancel = workerCancel
		s.batchItemCancel = nil
		s.batchDone = done
		s.batchMu.Unlock()

		handedOff := firstSrc
		firstSrc = nil
		stCopy := cloneBatchStatus(st)
		emitBatchTranslationProgress(stCopy)
		go s.runBatchWorker(workerCtx, workerCancel, done, handedOff, client, sem, diskCache, store, cfg, jobID)
		return &stCopy, nil
	}
}

// GetBatchTranslationStatus returns a snapshot of the active or most recent archive batch translation queue.
func (s *ComicService) GetBatchTranslationStatus() BatchTranslationStatus {
	s.batchMu.Lock()
	defer s.batchMu.Unlock()
	return cloneBatchStatus(s.batchStatus)
}

// RemoveQueuedArchiveTranslation removes a pending archive from the waiting queue without interrupting the active archive.
func (s *ComicService) RemoveQueuedArchiveTranslation(path string) BatchTranslationStatus {
	trimmed := strings.TrimSpace(path)
	target := trimmed
	if canonical, err := canonicalizePath(trimmed); err == nil && canonical != "" {
		target = canonical
	}

	s.batchMu.Lock()
	removed := 0
	if target != "" && len(s.batchQueue) > 0 {
		filtered := make([]BatchQueueItem, 0, len(s.batchQueue))
		for _, item := range s.batchQueue {
			if item.Path == target || (trimmed != "" && item.Path == trimmed) {
				removed++
				continue
			}
			filtered = append(filtered, item)
		}
		if removed > 0 {
			s.batchQueue = filtered
			s.batchStatus.TotalJobs -= removed
			minJobs := s.batchStatus.CompletedJobs
			if s.batchStatus.Running {
				minJobs++
			}
			if s.batchStatus.TotalJobs < minJobs {
				s.batchStatus.TotalJobs = minJobs
			}
			s.batchStatus.Queue = cloneBatchQueue(s.batchQueue)
		}
	}
	st := cloneBatchStatus(s.batchStatus)
	s.batchMu.Unlock()

	if removed > 0 {
		emitBatchTranslationProgress(st)
	}
	return st
}

// SkipCurrentBatchTranslation aborts the currently translating archive and advances to the next queued item.
func (s *ComicService) SkipCurrentBatchTranslation() BatchTranslationStatus {
	s.batchMu.Lock()
	itemCancel := s.batchItemCancel
	st := cloneBatchStatus(s.batchStatus)
	s.batchMu.Unlock()

	if itemCancel != nil {
		itemCancel()
	}
	return st
}

// CancelBatchTranslation cancels the active archive and clears any queued archives.
func (s *ComicService) CancelBatchTranslation() BatchTranslationStatus {
	s.batchMu.Lock()
	workerCancel := s.batchWorkerCancel
	s.batchQueue = nil
	s.batchStatus.Queue = nil
	changed := false
	if workerCancel != nil && s.batchStatus.Running {
		s.batchStatus.Canceled = true
		if s.batchStatus.CompletedJobs+1 < s.batchStatus.TotalJobs {
			s.batchStatus.TotalJobs = s.batchStatus.CompletedJobs + 1
		}
		changed = true
	}
	st := cloneBatchStatus(s.batchStatus)
	s.batchMu.Unlock()

	if changed {
		emitBatchTranslationProgress(st)
	}
	if workerCancel != nil {
		workerCancel()
	}
	return st
}

func (s *ComicService) runBatchWorker(
	workerCtx context.Context,
	workerCancel context.CancelFunc,
	done chan struct{},
	curSrc pageSource,
	client *http.Client,
	sem chan struct{},
	diskCache *TranslationDiskCache,
	store *TranslationStore,
	initialCfg TranslationSettings,
	jobID uint64,
) {
	defer close(done)
	defer workerCancel()

	for curSrc != nil {
		if workerCtx.Err() != nil {
			_ = curSrc.Close()
			break
		}

		cfg := initialCfg
		if store != nil {
			cfg = store.Get()
		}
		cfgKey := translationConfigKey(cfg)

		itemCtx, itemCancel := context.WithCancel(workerCtx)
		s.batchMu.Lock()
		if s.batchStatus.JobID == jobID {
			s.batchItemCancel = itemCancel
		}
		s.batchMu.Unlock()

		s.translateSingleArchive(itemCtx, curSrc, client, sem, diskCache, cfg, cfgKey, jobID)
		itemCancel()
		_ = curSrc.Close()
		curSrc = nil

		s.batchMu.Lock()
		if s.batchStatus.JobID == jobID {
			s.batchItemCancel = nil
		}
		s.batchMu.Unlock()

		if workerCtx.Err() != nil {
			break
		}

		var nextItem *BatchQueueItem
		for {
			s.batchMu.Lock()
			if s.batchStatus.JobID != jobID || workerCtx.Err() != nil {
				s.batchMu.Unlock()
				break
			}
			s.batchStatus.CompletedJobs++
			if len(s.batchQueue) == 0 {
				s.batchMu.Unlock()
				break
			}
			popped := s.batchQueue[0]
			s.batchQueue = s.batchQueue[1:]
			s.batchStatus.Archive = popped.Path
			s.batchStatus.Title = popped.Title
			s.batchStatus.Total = 0
			s.batchStatus.Completed = 0
			s.batchStatus.CachedHits = 0
			s.batchStatus.Translated = 0
			s.batchStatus.Skipped = 0
			s.batchStatus.Failed = 0
			s.batchStatus.LastError = ""
			s.batchStatus.Queue = cloneBatchQueue(s.batchQueue)
			s.batchMu.Unlock()

			nextSrc, openErr := openPageSource(popped.Path)
			if openErr != nil {
				userErr := userFacingOpenError(openErr)
				s.updateBatchProgress(jobID, func(st *BatchTranslationStatus) {
					st.Failed = 1
					st.LastError = userErr.Error()
				})
				continue
			}

			nextItem = &popped
			curSrc = nextSrc
			s.updateBatchProgress(jobID, func(st *BatchTranslationStatus) {
				st.Archive = nextSrc.Path()
				st.Title = nextSrc.Title()
				st.Total = nextSrc.PageCount()
			})
			break
		}
		if nextItem == nil {
			break
		}
	}

	s.batchMu.Lock()
	var finalStatus *BatchTranslationStatus
	if s.batchStatus.JobID == jobID {
		s.batchStatus.Running = false
		s.batchQueue = nil
		s.batchStatus.Queue = nil
		if workerCtx.Err() != nil {
			s.batchStatus.Canceled = true
		}
		if s.batchDone == done {
			s.batchItemCancel = nil
			s.batchWorkerCancel = nil
			s.batchDone = nil
		}
		copySt := cloneBatchStatus(s.batchStatus)
		finalStatus = &copySt
	}
	s.batchMu.Unlock()

	if finalStatus != nil {
		emitBatchTranslationProgress(*finalStatus)
	}
}

func (s *ComicService) translateSingleArchive(
	itemCtx context.Context,
	src pageSource,
	client *http.Client,
	sem chan struct{},
	diskCache *TranslationDiskCache,
	cfg TranslationSettings,
	cfgKey string,
	jobID uint64,
) {
	total := src.PageCount()
	archivePath := src.Path()

	for i := 0; i < total; i++ {
		if itemCtx.Err() != nil {
			break
		}

		desc := src.PageDescriptor(i)
		mime := strings.ToLower(strings.TrimSpace(desc.Mime))
		if !strings.HasPrefix(mime, "image/") || mime == "image/gif" {
			s.updateBatchProgress(jobID, func(st *BatchTranslationStatus) {
				st.Completed++
				st.Skipped++
			})
			continue
		}

		ps, err := src.StreamPage(i)
		if err != nil {
			s.updateBatchProgress(jobID, func(st *BatchTranslationStatus) {
				st.Completed++
				st.Failed++
				st.LastError = err.Error()
			})
			continue
		}

		pageCtx, pageCancel := context.WithTimeout(itemCtx, translationTimeout)
		tr, cacheHit, err := translateStreamWithDecoder(
			pageCtx,
			sem,
			client,
			diskCache,
			ps,
			i,
			cfg,
			cfgKey,
			false,
			func() (image.Image, error) {
				imgCfg, cfgErr := decodePageConfig(ps)
				if cfgErr != nil {
					return nil, cfgErr
				}
				if int64(imgCfg.Width)*int64(imgCfg.Height) > maxUpscaleSourcePixels {
					return nil, errUpscaleBounds
				}
				return decodePageImage(ps)
			},
		)
		pageCancel()

		if itemCtx.Err() != nil {
			break
		}

		if err != nil {
			s.updateBatchProgress(jobID, func(st *BatchTranslationStatus) {
				st.Completed++
				st.Failed++
				st.LastError = err.Error()
			})
			continue
		}

		s.seedActiveTranslationCache(archivePath, i, cfgKey, tr)
		s.updateBatchProgress(jobID, func(st *BatchTranslationStatus) {
			st.Completed++
			if cacheHit {
				st.CachedHits++
			} else {
				st.Translated++
			}
		})
	}
}

func (s *ComicService) updateBatchProgress(jobID uint64, mutate func(st *BatchTranslationStatus)) {
	s.batchMu.Lock()
	if s.batchStatus.JobID != jobID {
		s.batchMu.Unlock()
		return
	}
	mutate(&s.batchStatus)
	st := cloneBatchStatus(s.batchStatus)
	s.batchMu.Unlock()
	emitBatchTranslationProgress(st)
}

func (s *ComicService) seedActiveTranslationCache(archivePath string, pageIndex int, cfgKey string, tr *PageTranslation) {
	if tr == nil || archivePath == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || s.active.source == nil || s.active.source.Path() != archivePath {
		return
	}
	key := translationCacheKey{
		generation: s.active.generation,
		pageIndex:  pageIndex,
		configKey:  cfgKey,
	}
	s.translationCache[key] = clonePageTranslation(tr)
}

func emitBatchTranslationProgress(st BatchTranslationStatus) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit(translationBatchEventName, st)
}
