package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CacheEntry is the JSON payload persisted for a cached chat or embedding response.
type CacheEntry struct {
	Fingerprint      string    `json:"fingerprint"`
	Kind             string    `json:"kind"` // chat | embedding
	Model            string    `json:"model,omitempty"`
	Content          string    `json:"content,omitempty"`
	Vector           []float32 `json:"vector,omitempty"`
	PromptTokens     int       `json:"prompt_tokens,omitempty"`
	CompletionTokens int       `json:"completion_tokens,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// FileCache stores content-addressed JSON entries under <dir>/<2hex>/<sha256>.json.
type FileCache struct {
	dir string
	mu  sync.RWMutex
}

// NewFileCache creates (if needed) and returns a file-backed cache rooted at dir.
func NewFileCache(dir string) (*FileCache, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("llm: cache directory is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("llm: create cache dir: %w", err)
	}
	return &FileCache{dir: dir}, nil
}

// Dir returns the cache root directory.
func (c *FileCache) Dir() string {
	return c.dir
}

// ChatFingerprint returns a stable SHA-256 fingerprint for a chat request.
func ChatFingerprint(req ChatRequest) string {
	return chatFingerprint(req, req.JSONSchema != nil, req.Temperature)
}

const cacheFormatVersion = "v2"

func chatFingerprint(req ChatRequest, jsonMode bool, temperature float64) string {
	return chatFingerprintWithEnv(req, "", jsonMode, temperature)
}

func chatFingerprintWithEnv(req ChatRequest, baseURL string, jsonMode bool, temperature float64) string {
	canonicalMessages, _ := json.Marshal(req.Messages)
	schemaBytes, _ := json.Marshal(req.JSONSchema)
	schemaHash := sha256.Sum256(schemaBytes)
	mode := "text"
	if jsonMode {
		mode = "json"
	}

	h := sha256.New()
	h.Write([]byte(cacheFormatVersion))
	h.Write([]byte{0})
	h.Write([]byte(mode))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimRight(baseURL, "/")))
	h.Write([]byte{0})
	h.Write([]byte(req.Model))
	h.Write([]byte{0})
	h.Write([]byte(strconv.Itoa(req.MaxTokens)))
	h.Write([]byte{0})
	h.Write(canonicalMessages)
	h.Write([]byte{0})
	h.Write(schemaHash[:])
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatFloat(temperature, 'f', -1, 64)))
	return hex.EncodeToString(h.Sum(nil))
}

// EmbeddingFingerprint returns a stable SHA-256 fingerprint for an embedding input.
func EmbeddingFingerprint(model, text string) string {
	return EmbeddingFingerprintWithLimit(model, 0, text)
}

// EmbeddingFingerprintWithLimit includes maxInputRunes so chunked vs unchunked embeddings never collide.
func EmbeddingFingerprintWithLimit(model string, maxInputRunes int, text string) string {
	return EmbeddingFingerprintWithBaseURL("", model, maxInputRunes, text)
}

// EmbeddingFingerprintWithBaseURL isolates embedding cache entries by endpoint base URL.
func EmbeddingFingerprintWithBaseURL(baseURL, model string, maxInputRunes int, text string) string {
	h := sha256.New()
	h.Write([]byte(cacheFormatVersion))
	h.Write([]byte{0})
	h.Write([]byte("embed"))
	h.Write([]byte{0})
	h.Write([]byte(baseURL))
	h.Write([]byte{0})
	h.Write([]byte(model))
	h.Write([]byte{0})
	h.Write([]byte(strconv.Itoa(maxInputRunes)))
	h.Write([]byte{0})
	h.Write([]byte(text))
	return hex.EncodeToString(h.Sum(nil))
}

func (c *FileCache) path(key string) (string, error) {
	if key == "" || strings.ContainsAny(key, `/\`) || strings.Contains(key, "..") {
		return "", errors.New("llm: invalid cache key")
	}
	bucket := "00"
	if len(key) >= 2 {
		bucket = key[:2]
	}
	return filepath.Join(c.dir, bucket, key+".json"), nil
}

// Get returns the cached entry for fingerprint, if present and readable.
func (c *FileCache) Get(fingerprint string) (*CacheEntry, bool) {
	p, err := c.path(fingerprint)
	if err != nil {
		return nil, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var entry CacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}
	return &entry, true
}

// Put atomically writes entry under fingerprint (temp file + rename).
func (c *FileCache) Put(fingerprint string, entry *CacheEntry) error {
	if entry == nil {
		return errors.New("llm: nil cache entry")
	}
	p, err := c.path(fingerprint)
	if err != nil {
		return err
	}
	copyEntry := *entry
	if copyEntry.Fingerprint == "" {
		copyEntry.Fingerprint = fingerprint
	}
	if copyEntry.CreatedAt.IsZero() {
		copyEntry.CreatedAt = time.Now().UTC()
	}
	data, err := json.Marshal(copyEntry)
	if err != nil {
		return fmt.Errorf("llm: marshal cache entry: %w", err)
	}

	dir := filepath.Dir(p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("llm: create cache bucket: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("llm: create temp cache file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("llm: write cache entry: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("llm: sync cache entry: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("llm: close cache entry: %w", err)
	}
	if err := os.Rename(tmpName, p); err != nil {
		return fmt.Errorf("llm: commit cache entry: %w", err)
	}
	cleanup = false
	return nil
}
