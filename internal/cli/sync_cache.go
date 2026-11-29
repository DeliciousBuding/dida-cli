package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/config"
	"github.com/DeliciousBuding/dida-cli/internal/identity"
	"github.com/DeliciousBuding/dida-cli/internal/webapi"
)

const (
	defaultSyncCacheTTL = 10 * time.Second
	maxSyncCacheTTL     = 5 * time.Minute
)

type syncCacheEntry struct {
	CredFP   string             `json:"credFp"`
	BaseURL  string             `json:"baseUrl"`
	CachedAt int64              `json:"cachedAt"`
	Payload  webapi.SyncPayload `json:"payload"`
}

func syncCachePath() string {
	return filepath.Join(config.DefaultDir(), "sync-cache.json")
}

// syncCacheTTL resolves the active short-TTL local sync cache duration.
// Set DIDA_SYNC_CACHE_TTL=0 (or "off"/"false") to disable caching completely.
// Set a Go duration such as "30s" to tune the TTL (capped at 5m).
// Default is 10s when not overridden.
func syncCacheTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv("DIDA_SYNC_CACHE_TTL"))
	if raw == "" {
		return defaultSyncCacheTTL
	}
	lower := strings.ToLower(raw)
	if lower == "0" || lower == "off" || lower == "false" || lower == "none" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0
	}
	if d > maxSyncCacheTTL {
		return maxSyncCacheTTL
	}
	return d
}

func loadCachedSyncPayload(credFP string, baseURL string, ttl time.Duration, now time.Time) (webapi.SyncPayload, bool) {
	if ttl <= 0 || credFP == "" {
		return webapi.SyncPayload{}, false
	}
	data, err := os.ReadFile(syncCachePath())
	if err != nil {
		return webapi.SyncPayload{}, false
	}
	var entry syncCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return webapi.SyncPayload{}, false
	}
	if entry.CredFP != credFP || entry.BaseURL != baseURL {
		return webapi.SyncPayload{}, false
	}
	age := now.Sub(time.UnixMilli(entry.CachedAt))
	if age < 0 || age > ttl {
		return webapi.SyncPayload{}, false
	}
	return entry.Payload, true
}

func saveCachedSyncPayload(credFP string, baseURL string, payload webapi.SyncPayload, now time.Time) {
	if credFP == "" {
		return
	}
	target := syncCachePath()
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	entry := syncCacheEntry{
		CredFP:   credFP,
		BaseURL:  baseURL,
		CachedAt: now.UnixMilli(),
		Payload:  payload,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".dida-sync-cache-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return
	}
	cleanup = false
}

// invalidateSyncCache deletes the local sync snapshot immediately after any
// local write or auth state change so subsequent reads always see fresh state.
func invalidateSyncCache() {
	_ = os.Remove(syncCachePath())
}

func syncCacheKey(client *webapi.Client) (string, string) {
	if client == nil {
		return "", ""
	}
	return identity.CredentialFingerprint(client.Token), strings.TrimRight(client.BaseURL, "/")
}
