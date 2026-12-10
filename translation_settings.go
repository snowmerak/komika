package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	defaultTranslationEndpoint       = "http://macstudio:1234/v1"
	defaultDetectionModel            = "qwen4-35b-a3b-uncensored"
	defaultTranslationModel          = "gemma4-26b-a4b-qat-uncensored-hauhaucs-balanced-mtp"
	defaultTranslationTargetLanguage = "Korean"
	defaultTranslationReasoningMode  = "none"
	defaultTranslationPrefetchAhead  = 2
	maxTranslationPrefetchAhead      = 10
)

// TranslationSettings controls still-image bubble overlay display and automatic VLM translation.
type TranslationSettings struct {
	Enabled          bool   `json:"enabled"`
	AutoTranslate    bool   `json:"autoTranslate"`
	Endpoint         string `json:"endpoint"`
	Model            string `json:"model"`
	TranslationModel string `json:"translationModel"`
	APIKey           string `json:"apiKey"`
	TargetLanguage   string `json:"targetLanguage"`
	ReasoningMode    string `json:"reasoningMode"` // "none" | "default"
	PrefetchAhead    int    `json:"prefetchAhead"` // 0..10 pages ahead
}

type diskTranslationSettings struct {
	Enabled          bool   `json:"enabled"`
	AutoTranslate    *bool  `json:"autoTranslate"`
	Endpoint         string `json:"endpoint"`
	Model            string `json:"model"`
	TranslationModel string `json:"translationModel"`
	APIKey           string `json:"apiKey"`
	TargetLanguage   string `json:"targetLanguage"`
	ReasoningMode    string `json:"reasoningMode"`
	PrefetchAhead    *int   `json:"prefetchAhead"`
}

// TranslationStore owns in-memory translation settings and atomic JSON persistence.
type TranslationStore struct {
	mu       sync.Mutex
	path     string
	settings TranslationSettings
}

func defaultTranslationSettings() TranslationSettings {
	return TranslationSettings{
		Enabled:          false,
		AutoTranslate:    false,
		Endpoint:         defaultTranslationEndpoint,
		Model:            defaultDetectionModel,
		TranslationModel: defaultTranslationModel,
		APIKey:           "",
		TargetLanguage:   defaultTranslationTargetLanguage,
		ReasoningMode:    defaultTranslationReasoningMode,
		PrefetchAhead:    defaultTranslationPrefetchAhead,
	}
}

// NewTranslationStore loads ${configDir}/komika/translation.json.
func NewTranslationStore() (*TranslationStore, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return NewTranslationStoreAt(filepath.Join(cfg, "komika"))
}

// NewTranslationStoreAt loads/creates translation.json under dir.
func NewTranslationStoreAt(dir string) (*TranslationStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &TranslationStore{
		path:     filepath.Join(dir, "translation.json"),
		settings: defaultTranslationSettings(),
	}
	if err := s.load(); err != nil {
		// Missing or corrupt settings start with defaults rather than blocking startup.
		s.settings = defaultTranslationSettings()
	}
	return s, nil
}

func (s *TranslationStore) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var disk diskTranslationSettings
	if err := json.Unmarshal(data, &disk); err != nil {
		return err
	}
	prefetchAhead := defaultTranslationPrefetchAhead
	if disk.PrefetchAhead != nil {
		prefetchAhead = *disk.PrefetchAhead
	}
	autoTranslate := disk.Enabled
	if disk.AutoTranslate != nil {
		autoTranslate = *disk.AutoTranslate
	}
	norm, err := normalizeTranslationSettings(TranslationSettings{
		Enabled:          disk.Enabled,
		AutoTranslate:    autoTranslate,
		Endpoint:         disk.Endpoint,
		Model:            disk.Model,
		TranslationModel: disk.TranslationModel,
		APIKey:           disk.APIKey,
		TargetLanguage:   disk.TargetLanguage,
		ReasoningMode:    disk.ReasoningMode,
		PrefetchAhead:    prefetchAhead,
	})
	if err != nil {
		return err
	}
	s.settings = norm
	return nil
}

// validateTranslationEndpoint validates an OpenAI-compatible HTTP(S) base URL and strips trailing slashes.
func validateTranslationEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultTranslationEndpoint, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid translation endpoint URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return "", errors.New("translation endpoint must be an http:// or https:// URL with a host")
	}
	u.RawQuery = ""
	u.Fragment = ""
	normalized := strings.TrimRight(u.String(), "/")
	return normalized, nil
}

func normalizeTranslationSettings(in TranslationSettings) (TranslationSettings, error) {
	endpoint, err := validateTranslationEndpoint(in.Endpoint)
	if err != nil {
		return TranslationSettings{}, err
	}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = defaultDetectionModel
	}
	translationModel := strings.TrimSpace(in.TranslationModel)
	if translationModel == "" {
		translationModel = model
	}
	targetLang := strings.TrimSpace(in.TargetLanguage)
	if targetLang == "" {
		targetLang = defaultTranslationTargetLanguage
	}
	reasoningMode := strings.ToLower(strings.TrimSpace(in.ReasoningMode))
	if reasoningMode == "" {
		reasoningMode = defaultTranslationReasoningMode
	}
	if reasoningMode != "none" && reasoningMode != "default" {
		return TranslationSettings{}, errors.New("reasoningMode must be \"none\" or \"default\"")
	}
	if in.PrefetchAhead < 0 || in.PrefetchAhead > maxTranslationPrefetchAhead {
		return TranslationSettings{}, fmt.Errorf("prefetchAhead must be between 0 and %d", maxTranslationPrefetchAhead)
	}
	return TranslationSettings{
		Enabled:          in.Enabled,
		AutoTranslate:    in.AutoTranslate,
		Endpoint:         endpoint,
		Model:            model,
		TranslationModel: translationModel,
		APIKey:           strings.TrimSpace(in.APIKey),
		TargetLanguage:   targetLang,
		ReasoningMode:    reasoningMode,
		PrefetchAhead:    in.PrefetchAhead,
	}, nil
}

// Get returns a copy of the current translation settings.
func (s *TranslationStore) Get() TranslationSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// Update validates, persists, and applies updated translation settings.
func (s *TranslationStore) Update(next TranslationSettings) (TranslationSettings, error) {
	norm, err := normalizeTranslationSettings(next)
	if err != nil {
		return TranslationSettings{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if norm == s.settings {
		return s.settings, nil
	}
	if err := s.persistLocked(norm); err != nil {
		return TranslationSettings{}, err
	}
	s.settings = norm
	return s.settings, nil
}

func (s *TranslationStore) persistLocked(candidate TranslationSettings) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(candidate, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), "translation-*.tmp")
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
	if err := os.Rename(tmpName, s.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// translationConfigKey partitions cached translations strictly by target language (combined with image hash on disk)
// so changing endpoint, OCR/translation models, or reasoning mode reuses existing cached translations unless re-translated.
func translationConfigKey(s TranslationSettings) string {
	lang := strings.ToLower(strings.TrimSpace(s.TargetLanguage))
	if lang == "" {
		lang = strings.ToLower(defaultTranslationTargetLanguage)
	}
	sum := sha256.Sum256([]byte(lang))
	return hex.EncodeToString(sum[:])
}
