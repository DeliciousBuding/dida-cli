package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGuardRootCommandsMatchCompletionAndHelp enforces cross-surface parity:
// every command dispatched by rootCommands() (plus built-in "version") MUST appear
// in completionCommands() and printHelp(), and vice versa — preventing silent drift
// when commands are added or renamed.
func TestGuardRootCommandsMatchCompletionAndHelp(t *testing.T) {
	t.Parallel()

	rootSet := map[string]bool{"version": true}
	for _, cmd := range rootCommands("test") {
		if rootSet[cmd.Name] {
			t.Errorf("duplicate root command %q", cmd.Name)
		}
		rootSet[cmd.Name] = true
	}

	compSet := map[string]bool{}
	for _, cmd := range completionCommands() {
		if compSet[cmd.Name] {
			t.Errorf("duplicate completion command %q", cmd.Name)
		}
		compSet[cmd.Name] = true
		if !rootSet[cmd.Name] {
			t.Errorf("completion command %q is missing from rootCommands()", cmd.Name)
		}
	}
	for name := range rootSet {
		if !compSet[name] {
			t.Errorf("root command %q is missing from completionCommands()", name)
		}
	}

	var helpBuf bytes.Buffer
	printHelp(&helpBuf)
	helpText := helpBuf.String()
	for name := range rootSet {
		if !strings.Contains(helpText, "  "+name+" ") {
			t.Errorf("root command %q is missing from printHelp()", name)
		}
	}
}

// TestGuardZeroExternalGoDependencies enforces the non-negotiable repo rule that
// go.mod must contain zero third-party Go module dependencies (require directives).
func TestGuardZeroExternalGoDependencies(t *testing.T) {
	t.Parallel()
	goModPath := filepath.Join("..", "..", "go.mod")
	data, err := os.ReadFile(goModPath)
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "require ") || trimmed == "require (" {
			t.Fatalf("go.mod must have zero external dependencies, found: %q", trimmed)
		}
	}
}

// TestGuardChannelIsolation verifies that the three auth channels (webapi,
// officialmcp, openapi) never cross-import each other.
func TestGuardChannelIsolation(t *testing.T) {
	t.Parallel()
	channels := map[string][]string{
		"webapi":      {"internal/officialmcp", "internal/openapi"},
		"officialmcp": {"internal/webapi", "internal/openapi"},
		"openapi":     {"internal/webapi", "internal/officialmcp"},
	}
	for pkg, forbidden := range channels {
		dir := filepath.Join("..", pkg)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %s: %v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			src, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatalf("read %s/%s: %v", pkg, entry.Name(), err)
			}
			content := string(src)
			for _, bad := range forbidden {
				if strings.Contains(content, bad) {
					t.Errorf("channel isolation violated: internal/%s/%s imports %s", pkg, entry.Name(), bad)
				}
			}
		}
	}
}

// TestGuardOfficialMCPToolsCacheHonorsServerTTLandCredIsolation verifies that
// official tools / official show cache the server's tool catalog respecting ttlMs,
// isolate by credential fingerprint, and honor DIDA_MCP_TOOLS_CACHE=0.
func TestGuardOfficialMCPToolsCacheHonorsServerTTLandCredIsolation(t *testing.T) {
	t.Setenv("DIDA_CONFIG_DIR", t.TempDir())
	t.Setenv("DIDA_MCP_TOOLS_CACHE", "")

	listCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		method, _ := req["method"].(string)
		switch method {
		case "server/discover":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result":  map[string]any{"supportedVersions": []string{"2026-07-28"}},
			})
		case "tools/list":
			listCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "list_projects", "description": "List all projects", "inputSchema": map[string]any{"type": "object"}},
					},
					"_meta": map[string]any{
						"cacheScope": "user",
						"ttlMs":      60000,
					},
				},
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv("DIDA_MCP_BASE_URL", server.URL)
	t.Setenv("DIDA365_TOKEN", "dp_token_alpha")

	// 1. First `official tools` fetches from server (listCalls=1).
	var stdout, stderr bytes.Buffer
	if code := Run([]string{"official", "tools", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("official tools failed: %d %s %s", code, stdout.String(), stderr.String())
	}
	if listCalls != 1 {
		t.Fatalf("listCalls = %d, want 1", listCalls)
	}

	// 2. Follow-up `official show list_projects` hits local TTL cache (still listCalls=1).
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"official", "show", "list_projects", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("official show failed: %d %s %s", code, stdout.String(), stderr.String())
	}
	if listCalls != 1 {
		t.Fatalf("listCalls after cached official show = %d, want 1", listCalls)
	}

	// 3. Switching token misses cache (listCalls=2).
	t.Setenv("DIDA365_TOKEN", "dp_token_beta")
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"official", "tools", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("official tools (beta) failed: %d %s", code, stderr.String())
	}
	if listCalls != 2 {
		t.Fatalf("listCalls after token switch = %d, want 2", listCalls)
	}

	// 4. DIDA_MCP_TOOLS_CACHE=0 bypasses cache (listCalls=3).
	t.Setenv("DIDA_MCP_TOOLS_CACHE", "0")
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"official", "tools", "--json"}, "test-version", &stdout, &stderr); code != 0 {
		t.Fatalf("official tools (uncached) failed: %d %s", code, stderr.String())
	}
	if listCalls != 3 {
		t.Fatalf("listCalls with cache disabled = %d, want 3", listCalls)
	}
}
