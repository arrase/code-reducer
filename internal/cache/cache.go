package cache

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	cacheDirPerm  = 0755
	cacheFilePerm = 0600
	fileExtension = ".json"
)

type Entry struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind"`
	Target    string    `json:"target"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

type Stats struct {
	Entries    int
	TotalBytes int64
	ByKind     map[string]int
}

type Store struct {
	dir string
}

func Open(repoRoot string) (*Store, error) {
	dir := filepath.Join(repoRoot, ".code-reducer", "cache")
	if err := os.MkdirAll(dir, cacheDirPerm); err != nil {
		return nil, fmt.Errorf("create cache directory: %w", err)
	}
	return &Store{dir: dir}, nil
}

func (s *Store) Dir() string {
	return s.dir
}

func (s *Store) Get(key string) (Entry, bool, error) {
	if err := validateKey(key); err != nil {
		return Entry{}, false, err
	}

	data, err := os.ReadFile(s.entryPath(key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Entry{}, false, nil
		}
		return Entry{}, false, fmt.Errorf("read cache entry %s: %w", key, err)
	}

	var entry Entry
	if err := json.Unmarshal(data, &entry); err != nil {
		return Entry{}, false, fmt.Errorf("decode cache entry %s: %w", key, err)
	}
	if entry.Key != key {
		return Entry{}, false, fmt.Errorf("cache entry key mismatch: file %s contains key %q", key, entry.Key)
	}
	return entry, true, nil
}

func (s *Store) Put(entry Entry) error {
	if err := validateKey(entry.Key); err != nil {
		return err
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode cache entry %s: %w", entry.Key, err)
	}

	tmp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp cache file: %w", err)
	}
	tmpPath := tmp.Name()

	if err := tmp.Chmod(cacheFilePerm); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("chmod temp cache file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write temp cache file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("close temp cache file: %w", err)
	}
	if err := os.Rename(tmpPath, s.entryPath(entry.Key)); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("rename cache entry %s: %w", entry.Key, err)
	}
	return nil
}

func (s *Store) Prune(activeKeys map[string]struct{}) (int, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, fmt.Errorf("read cache directory: %w", err)
	}

	removed := 0
	for _, item := range entries {
		if item.IsDir() || !strings.HasSuffix(item.Name(), fileExtension) {
			continue
		}
		key := strings.TrimSuffix(item.Name(), fileExtension)
		if _, keep := activeKeys[key]; keep {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, item.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, fmt.Errorf("remove stale cache entry %s: %w", key, err)
		}
		removed++
	}
	return removed, nil
}

func (s *Store) Clean() (int, error) {
	return s.Prune(nil)
}

func (s *Store) Stats() (Stats, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return Stats{}, fmt.Errorf("read cache directory: %w", err)
	}

	stats := Stats{ByKind: make(map[string]int)}
	for _, item := range entries {
		if item.IsDir() || !strings.HasSuffix(item.Name(), fileExtension) {
			continue
		}
		info, err := item.Info()
		if err != nil {
			return Stats{}, fmt.Errorf("stat cache entry %s: %w", item.Name(), err)
		}
		data, err := os.ReadFile(filepath.Join(s.dir, item.Name()))
		if err != nil {
			return Stats{}, fmt.Errorf("read cache entry %s: %w", item.Name(), err)
		}
		var meta struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return Stats{}, fmt.Errorf("decode cache entry %s: %w", item.Name(), err)
		}
		stats.Entries++
		stats.TotalBytes += info.Size()
		stats.ByKind[meta.Kind]++
	}
	return stats, nil
}

func (s *Store) entryPath(key string) string {
	return filepath.Join(s.dir, key+fileExtension)
}

func validateKey(key string) error {
	if key == "" {
		return fmt.Errorf("cache key cannot be empty")
	}
	for i := range len(key) {
		c := key[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		if !isDigit && !isLower && !isUpper && c != '-' && c != '_' {
			return fmt.Errorf("invalid cache key %q", key)
		}
	}
	return nil
}
