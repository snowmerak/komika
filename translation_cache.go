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
	defaultMaxTranslationDiskCacheBytes   = 64 << 20 // 64 MiB
	defaultMaxTranslationDiskCacheEntries = 5000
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
	mu         sync.Mutex
	dir        string
	maxBytes   int64
	maxEntries int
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
	return filepath.Join(c.dir, diskKey+".json")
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

	if err := os.MkdirAll(c.dir, 0o700); err != nil {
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

	tmp, err := os.CreateTemp(c.dir, "trcache-*.tmp")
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
	if err := os.Rename(tmpName, c.entryPath(diskKey)); err != nil {
		return err
	}
	cleanup = false

	c.pruneLocked()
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
			return nil
		}
		return err
	}
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := os.Remove(filepath.Join(c.dir, entry.Name())); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Stats returns the current number of cached entries and total byte size on disk.
func (c *TranslationDiskCache) Stats() TranslationCacheStats {
	if c == nil {
		return TranslationCacheStats{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return TranslationCacheStats{}
	}
	var stats TranslationCacheStats
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		stats.Entries++
		stats.Bytes += info.Size()
	}
	return stats
}

func (c *TranslationDiskCache) pruneLocked() {
	dirEntries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type cacheFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	files := make([]cacheFile, 0, len(dirEntries))
	var totalBytes int64
	for _, entry := range dirEntries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		sz := info.Size()
		totalBytes += sz
		files = append(files, cacheFile{
			path:    filepath.Join(c.dir, entry.Name()),
			size:    sz,
			modTime: info.ModTime(),
		})
	}
	if len(files) <= c.maxEntries && totalBytes <= c.maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.Before(files[j].modTime)
	})
	remaining := len(files)
	for _, f := range files {
		if remaining <= c.maxEntries && totalBytes <= c.maxBytes {
			break
		}
		if err := os.Remove(f.path); err == nil || os.IsNotExist(err) {
			remaining--
			totalBytes -= f.size
		}
	}
}
