package piagent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const modelDiskCacheTTL = 5 * time.Minute

type modelsDiskCacheEntry struct {
	UpdatedAt time.Time `json:"updated_at"`
	Models    []string  `json:"models"`
}

type thinkingDiskCacheEntry struct {
	UpdatedAt time.Time           `json:"updated_at"`
	Levels    map[string][]string `json:"levels"`
}

func (m *Manager) catalogCachePath(kind string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(m.Config.PiCommand))
	h.Write([]byte{0})
	h.Write([]byte(strings.Join(m.Config.PiCommandArgs, "\x00")))
	h.Write([]byte{0})
	h.Write([]byte(strings.Join(m.Config.PiArgs, "\x00")))
	sum := hex.EncodeToString(h.Sum(nil))[:16]
	return filepath.Join(home, ".config", "devx", "cache", kind+"-"+sum+".json")
}

func readModelsDiskCache(path string, ttl time.Duration) ([]string, bool) {
	if path == "" || ttl <= 0 {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entry modelsDiskCacheEntry
	if json.Unmarshal(data, &entry) != nil || len(entry.Models) == 0 || time.Since(entry.UpdatedAt) >= ttl {
		return nil, false
	}
	return entry.Models, true
}

func writeModelsDiskCache(path string, models []string) {
	if path == "" || len(models) == 0 {
		return
	}
	writeDiskCacheJSON(path, modelsDiskCacheEntry{UpdatedAt: time.Now(), Models: models})
}

func readThinkingDiskCache(path string, ttl time.Duration) (map[string][]string, bool) {
	if path == "" || ttl <= 0 {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entry thinkingDiskCacheEntry
	if json.Unmarshal(data, &entry) != nil || len(entry.Levels) == 0 || time.Since(entry.UpdatedAt) >= ttl {
		return nil, false
	}
	return entry.Levels, true
}

func writeThinkingDiskCache(path string, levels map[string][]string) {
	if path == "" || len(levels) == 0 {
		return
	}
	writeDiskCacheJSON(path, thinkingDiskCacheEntry{UpdatedAt: time.Now(), Levels: levels})
}

func writeDiskCacheJSON(path string, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".cache-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}
