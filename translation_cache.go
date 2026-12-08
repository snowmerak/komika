package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	translationDiskCacheSchemaVersion     = 1
	defaultMaxTranslationDiskCacheBytes   = 1 << 30 // 1 GiB
	defaultMaxTranslationDiskCacheEntries = 100_000
)

// TranslationCacheStats summarizes persistent disk translation cache usage.
type TranslationCacheStats struct {
	Entries int   `json:"entries"`
	Bytes   int64 `json:"bytes"`
}

type cachedDiskTranslation struct {
	SchemaVersion int                `json:"schemaVersion"`
	Model         string             `json:"model"`
	Bubbles       []TranslatedBubble `json:"bubbles"`
}

// TranslationDiskCache persists page translation results on disk keyed by image content hash and VLM config.
type TranslationDiskCache struct {
	mu          sync.Mutex
	dir         string
	maxBytes    int64
	maxEntries  int
	statsLoaded bool
	entryCount  int
	totalBytes  int64
}

type cachedDiskFile struct {
	path    string
	size    int64
	modTime time.Time
}

// NewTranslationDiskCache initializes the default cache at ${UserCacheDir}/komika/translation-cache.
func NewTranslationDiskCache() (*TranslationDiskCache, error) {
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base, err = os.UserConfigDir()
		if err != nil {
			return nil, err
		}
	}
	return NewTranslationDiskCacheAt(filepath.Join(base, "komika", "translation-cache"), 0, 0)
}

// NewTranslationDiskCacheAt initializes a bounded disk translation cache under dir.
func NewTranslationDiskCacheAt(dir string, maxBytes int64, maxEntries int) (*TranslationDiskCache, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("translation cache dir is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxTranslationDiskCacheBytes
	}
	if maxEntries <= 0 {
		maxEntries = defaultMaxTranslationDiskCacheEntries
	}
	return &TranslationDiskCache{
		dir:        dir,
		maxBytes:   maxBytes,
		maxEntries: maxEntries,
	}, nil
}

func translationDiskKey(imageHashHex, configKey string) string {
	sum := sha256.Sum256([]byte(imageHashHex + "\x00" + configKey))
	return hex.EncodeToString(sum[:])
}

func hashPageStream(ps pageStream) (string, error) {
	r, err := ps.open()
	if err != nil {
		return "", err
	}
	defer r.Close()

	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (c *TranslationDiskCache) entryPath(diskKey string) string {
	if len(diskKey) >= 2 && isShardDirName(diskKey[:2]) {
		return filepath.Join(c.dir, strings.ToLower(diskKey[:2]), diskKey+".json")
	}
	return filepath.Join(c.dir, diskKey+".json")
}

func (c *TranslationDiskCache) legacyEntryPath(diskKey string) string {
	return filepath.Join(c.dir, diskKey+".json")
}

func isShardDirName(name string) bool {
	if len(name) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		ch := name[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func (c *TranslationDiskCache) collectCacheFilesLocked() ([]cachedDiskFile, int64) {
	dirEntries, err := os.ReadDir(c.dir)
	if err != nil {
		return nil, 0
	}
	files := make([]cachedDiskFile, 0, len(dirEntries))
	var totalBytes int64
	appendJSONEntries := func(baseDir string, entries []os.DirEntry) {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			sz := info.Size()
			totalBytes += sz
			files = append(files, cachedDiskFile{
				path:    filepath.Join(baseDir, entry.Name()),
				size:    sz,
				modTime: info.ModTime(),
			})
		}
	}
	appendJSONEntries(c.dir, dirEntries)
	for _, entry := range dirEntries {
		if !entry.IsDir() || !isShardDirName(entry.Name()) {
			continue
		}
		shardDir := filepath.Join(c.dir, entry.Name())
		subEntries, err := os.ReadDir(shardDir)
		if err != nil {
			continue
		}
		appendJSONEntries(shardDir, subEntries)
	}
	return files, totalBytes
}

func (c *TranslationDiskCache) ensureStatsLocked() {
	if c.statsLoaded {
		return
	}
	files, total := c.collectCacheFilesLocked()
	c.entryCount = len(files)
	c.totalBytes = total
	c.statsLoaded = true
}

// Get loads a cached translation from disk if present and valid, updating its mtime for LRU eviction.
func (c *TranslationDiskCache) Get(diskKey string, pageIndex int) (*PageTranslation, bool) {
	if c == nil || diskKey == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	p := c.entryPath(diskKey)
	data, err := os.ReadFile(p)
	if err != nil && os.IsNotExist(err) {
		if legacy := c.legacyEntryPath(diskKey); legacy != p {
			if legacyData, legacyErr := os.ReadFile(legacy); legacyErr == nil {
				p = legacy
				data = legacyData
				err = nil
			}
		}
	}
	if err != nil {
		return nil, false
	}
	var disk cachedDiskTranslation
	if err := json.Unmarshal(data, &disk); err != nil || disk.SchemaVersion != translationDiskCacheSchemaVersion {
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)

	bubbles := make([]TranslatedBubble, len(disk.Bubbles))
	copy(bubbles, disk.Bubbles)
	return &PageTranslation{
		PageIndex: pageIndex,
		Model:     disk.Model,
		Bubbles:   bubbles,
	}, true
}

// Put writes a translation entry atomically to disk and enforces entry/byte LRU bounds.
func (c *TranslationDiskCache) Put(diskKey string, tr *PageTranslation) error {
	if c == nil || diskKey == "" || tr == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ensureStatsLocked()

	target := c.entryPath(diskKey)
	targetDir := filepath.Dir(target)
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}
	bubbles := make([]TranslatedBubble, len(tr.Bubbles))
	copy(bubbles, tr.Bubbles)
	payload := cachedDiskTranslation{
		SchemaVersion: translationDiskCacheSchemaVersion,
		Model:         tr.Model,
		Bubbles:       bubbles,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(targetDir, "trcache-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	prevInfo, prevErr := os.Stat(target)
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	cleanup = false

	if prevErr == nil {
		c.totalBytes += int64(len(data)) - prevInfo.Size()
	} else {
		c.entryCount++
		c.totalBytes += int64(len(data))
	}
	if legacy := c.legacyEntryPath(diskKey); legacy != target {
		if legacyInfo, legacyErr := os.Stat(legacy); legacyErr == nil {
			if rmErr := os.Remove(legacy); rmErr == nil {
				c.entryCount--
				c.totalBytes -= legacyInfo.Size()
			}
		}
	}
	if c.entryCount < 0 {
		c.entryCount = 0
	}
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}

	if c.entryCount > c.maxEntries || c.totalBytes > c.maxBytes {
		c.pruneLocked()
	}
	return nil
}

// Clear removes all cached translation files from disk.
func (c *TranslationDiskCache) Clear() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		if os.IsNotExist(err) {
			c.statsLoaded = true
			c.entryCount = 0
			c.totalBytes = 0
			return nil
		}
		return err
	}
	var firstErr error
	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(c.dir, name)
		if entry.IsDir() {
			if isShardDirName(name) {
				if err := os.RemoveAll(full); err != nil && !os.IsNotExist(err) && firstErr == nil {
					firstErr = err
				}
			}
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	c.statsLoaded = true
	c.entryCount = 0
	c.totalBytes = 0
	return firstErr
}

// Stats returns the current number of cached entries and total byte size on disk.
func (c *TranslationDiskCache) Stats() TranslationCacheStats {
	if c == nil {
		return TranslationCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ensureStatsLocked()
	return TranslationCacheStats{
		Entries: c.entryCount,
		Bytes:   c.totalBytes,
	}
}

func (c *TranslationDiskCache) pruneLocked() {
	files, totalBytes := c.collectCacheFilesLocked()
	c.entryCount = len(files)
	c.totalBytes = totalBytes
	c.statsLoaded = true
	if c.entryCount <= c.maxEntries && c.totalBytes <= c.maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if c.entryCount <= c.maxEntries && c.totalBytes <= c.maxBytes {
			break
		}
		if err := os.Remove(f.path); err == nil || os.IsNotExist(err) {
			c.entryCount--
			c.totalBytes -= f.size
		}
	}
	if c.entryCount < 0 {
		c.entryCount = 0
	}
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
}
