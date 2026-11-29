package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/auth"
)

func TestSyncCacheHitsAcrossReadsAndInvalidatesOnWriteAndSyncAll(t *testing.T) {
	t.Setenv("DIDA_CONFIG_DIR", t.TempDir())
	t.Setenv("DIDA_SYNC_CACHE_TTL", "30s")

	syncHits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/batch/check/0":
			syncHits++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"inboxId":    "inbox1",
				"checkPoint": int64(syncHits),
				"projectProfiles": []map[string]any{
					{"id": "p1", "name": "Work"},
				},
				"syncTaskBean": map[string]any{
					"update": []map[string]any{
						{"id": "t1", "projectId": "p1", "title": "Cached task", "status": 0},
					},
				},
			})
		case "/batch/task":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id2etag":  map[string]any{"t2": "e1"},
				"id2error": map[string]any{},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("DIDA_WEBAPI_BASE_URL", server.URL)

	if _, err := auth.SaveCookieToken("cookie-token-user-a"); err != nil {
		t.Fatalf("SaveCookieToken: %v", err)
	}

	// 1. First read misses cache -> 1 HTTP sync.
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"project", "list", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("project list failed: %d %s", code, stderr.String())
	}
	if syncHits != 1 {
		t.Fatalf("syncHits after first read = %d, want 1", syncHits)
	}

	// 2. Back-to-back reads hit cache -> still 1 HTTP sync.
	for _, cmd := range [][]string{
		{"task", "list", "--filter", "all", "--json"},
		{"folder", "list", "--json"},
		{"tag", "list", "--json"},
		{"quadrant", "list", "--json"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := Run(cmd, "test-version", &stdout, &stderr); code != 0 {
			t.Fatalf("%v failed: %d %s", cmd, code, stderr.String())
		}
	}
	if syncHits != 1 {
		t.Fatalf("syncHits after 4 cached reads = %d, want 1", syncHits)
	}

	// 3. Explicit `sync all` bypasses cache and refreshes it -> 2 HTTP syncs.
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"sync", "all", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("sync all failed: %d %s", code, stderr.String())
	}
	if syncHits != 2 {
		t.Fatalf("syncHits after sync all = %d, want 2", syncHits)
	}

	// 4. Write mutation invalidates cache immediately -> next read hits server (3 HTTP syncs).
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"task", "create", "--project", "p1", "--title", "New", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("task create failed: %d %s %s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"project", "list", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("project list post-write failed: %d %s", code, stderr.String())
	}
	if syncHits != 3 {
		t.Fatalf("syncHits after write invalidation = %d, want 3", syncHits)
	}

	// 5. Credential rotation isolates cache -> switching cookie misses cache (4 HTTP syncs).
	if _, err := auth.SaveCookieToken("cookie-token-user-b"); err != nil {
		t.Fatalf("SaveCookieToken user B: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"project", "list", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("project list user B failed: %d %s", code, stderr.String())
	}
	if syncHits != 4 {
		t.Fatalf("syncHits after credential rotation = %d, want 4", syncHits)
	}

	// 6. DIDA_SYNC_CACHE_TTL=0 disables caching completely -> 5 HTTP syncs.
	t.Setenv("DIDA_SYNC_CACHE_TTL", "0")
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"project", "list", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("project list uncached failed: %d %s", code, stderr.String())
	}
	if syncHits != 5 {
		t.Fatalf("syncHits with TTL=0 = %d, want 5", syncHits)
	}
}

func TestSyncCacheTTLAndJSONCompactMode(t *testing.T) {
	t.Setenv("DIDA_SYNC_CACHE_TTL", "99m")
	if got := syncCacheTTL(); got != maxSyncCacheTTL {
		t.Fatalf("syncCacheTTL(99m) = %v, want cap %v", got, maxSyncCacheTTL)
	}
	t.Setenv("DIDA_SYNC_CACHE_TTL", "off")
	if got := syncCacheTTL(); got != 0 {
		t.Fatalf("syncCacheTTL(off) = %v, want 0", got)
	}
	t.Setenv("DIDA_SYNC_CACHE_TTL", "")
	if got := syncCacheTTL(); got != defaultSyncCacheTTL {
		t.Fatalf("syncCacheTTL(default) = %v, want %v", got, defaultSyncCacheTTL)
	}

	t.Setenv("DIDA_JSON_COMPACT", "1")
	var compactBuf bytes.Buffer
	if code := writeJSON(&compactBuf, envelope{OK: true, Command: "doctor", Data: map[string]any{"a": 1, "b": 2}}); code != 0 {
		t.Fatalf("writeJSON compact failed: %d", code)
	}
	out := strings.TrimSpace(compactBuf.String())
	if strings.Contains(out, "\n") {
		t.Fatalf("DIDA_JSON_COMPACT=1 produced multi-line JSON: %q", out)
	}
	if got := time.Now(); got.IsZero() {
		t.Fatal("unreachable")
	}
}
