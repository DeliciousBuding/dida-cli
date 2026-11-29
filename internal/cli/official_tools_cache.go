package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/config"
	"github.com/DeliciousBuding/dida-cli/internal/identity"
	"github.com/DeliciousBuding/dida-cli/internal/officialmcp"
)

const (
	defaultMCPToolsCacheTTL = 5 * time.Minute
	maxMCPToolsCacheTTL     = 30 * time.Minute
)

type mcpToolsCacheEntry struct {
	CredFP     string             `json:"credFp"`
	URL        string             `json:"url"`
	CachedAt   int64              `json:"cachedAt"`
	CacheScope string             `json:"cacheScope,omitempty"`
	TTLMs      int64              `json:"ttlMs,omitempty"`
	Tools      []officialmcp.Tool `json:"tools"`
}

func mcpToolsCachePath() string {
	return filepath.Join(config.DefaultDir(), "official-mcp-tools-cache.json")
}

func mcpToolsCacheDisabled() bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("DIDA_MCP_TOOLS_CACHE")))
	return raw == "0" || raw == "off" || raw == "false" || raw == "none"
}

func loadCachedMCPTools(credFP string, mcpURL string, now time.Time) (*mcpToolsCacheEntry, bool) {
	if mcpToolsCacheDisabled() || credFP == "" {
		return nil, false
	}
	data, err := os.ReadFile(mcpToolsCachePath())
	if err != nil {
		return nil, false
	}
	var entry mcpToolsCacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}
	if entry.CredFP != credFP || entry.URL != strings.TrimRight(mcpURL, "/") || len(entry.Tools) == 0 {
		return nil, false
	}
	ttl := defaultMCPToolsCacheTTL
	if entry.TTLMs > 0 {
		ttl = time.Duration(entry.TTLMs) * time.Millisecond
		if ttl > maxMCPToolsCacheTTL {
			ttl = maxMCPToolsCacheTTL
		}
	}
	age := now.Sub(time.UnixMilli(entry.CachedAt))
	if age < 0 || age > ttl {
		return nil, false
	}
	return &entry, true
}

func saveCachedMCPTools(credFP string, mcpURL string, scope string, ttlMs int64, tools []officialmcp.Tool, now time.Time) {
	if mcpToolsCacheDisabled() || credFP == "" || len(tools) == 0 {
		return
	}
	target := mcpToolsCachePath()
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	entry := mcpToolsCacheEntry{
		CredFP:     credFP,
		URL:        strings.TrimRight(mcpURL, "/"),
		CachedAt:   now.UnixMilli(),
		CacheScope: scope,
		TTLMs:      ttlMs,
		Tools:      tools,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".dida-mcp-tools-*")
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

func invalidateMCPToolsCache() {
	_ = os.Remove(mcpToolsCachePath())
}

func mcpToolsCacheKey(client *officialmcp.Client) (string, string) {
	if client == nil {
		return "", ""
	}
	return identity.CredentialFingerprint(client.Token), strings.TrimRight(client.URL, "/")
}
