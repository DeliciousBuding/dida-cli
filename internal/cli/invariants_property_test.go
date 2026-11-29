package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestInvariantsSafetyFlagsNeverSwallowed verifies the cross-command invariant:
// across every write parser that accepts string values, placing a safety/control
// flag (--dry-run, --yes, --json, -j, --help, -h, --occurrence) immediately after
// a value-taking flag MUST return a validation error instead of silently treating
// the safety flag as data.
func TestInvariantsSafetyFlagsNeverSwallowed(t *testing.T) {
	t.Parallel()
	safetyFlags := []string{"--dry-run", "--yes", "--json", "-j", "--help", "-h", "--occurrence"}

	type parserCase struct {
		name  string
		build func(flag string) []string
		parse func(args []string) error
	}

	cases := []parserCase{
		{
			name:  "task create --title",
			build: func(f string) []string { return []string{"--project", "inbox", "--title", f} },
			parse: func(a []string) error { _, err := parseTaskCreateFlags(a); return err },
		},
		{
			name:  "task update --title",
			build: func(f string) []string { return []string{"t1", "--project", "p1", "--title", f} },
			parse: func(a []string) error { _, err := parseTaskUpdateFlags(a); return err },
		},
		{
			name:  "task update --start",
			build: func(f string) []string { return []string{"t1", "--project", "p1", "--start", f} },
			parse: func(a []string) error { _, err := parseTaskUpdateFlags(a); return err },
		},
		{
			name: "task update --occurrence",
			build: func(f string) []string {
				return []string{"t1", "--project", "p1", "--occurrence", f, "--start", "2026-12-08"}
			},
			parse: func(a []string) error { _, err := parseTaskUpdateFlags(a); return err },
		},
		{
			name:  "project create --name",
			build: func(f string) []string { return []string{"--name", f} },
			parse: func(a []string) error { _, err := parseProjectCreateFlags(a); return err },
		},
		{
			name:  "project update --name",
			build: func(f string) []string { return []string{"p1", "--name", f} },
			parse: func(a []string) error { _, err := parseProjectUpdateFlags(a); return err },
		},
		{
			name:  "folder create --name",
			build: func(f string) []string { return []string{"--name", f} },
			parse: func(a []string) error { _, err := parseNamedCreateFlags(a); return err },
		},
		{
			name:  "folder update --name",
			build: func(f string) []string { return []string{"f1", "--name", f} },
			parse: func(a []string) error { _, err := parseNamedUpdateFlags(a, "folder update"); return err },
		},
		{
			name:  "tag create --name",
			build: func(f string) []string { return []string{"--name", f} },
			parse: func(a []string) error { _, err := parseTagCreateFlags(a); return err },
		},
		{
			name:  "tag update --color",
			build: func(f string) []string { return []string{"work", "--color", f} },
			parse: func(a []string) error { _, err := parseTagUpdateFlags(a); return err },
		},
		{
			name:  "column create --name",
			build: func(f string) []string { return []string{"--project", "p1", "--name", f} },
			parse: func(a []string) error { _, err := parseColumnCreateFlags(a); return err },
		},
		{
			name:  "comment create --text",
			build: func(f string) []string { return []string{"--project", "p1", "--task", "t1", "--text", f} },
			parse: func(a []string) error { _, err := parseCommentWriteFlags(a, "comment create", false); return err },
		},
		{
			name: "comment create --file",
			build: func(f string) []string {
				return []string{"--project", "p1", "--task", "t1", "--text", "ok", "--file", f}
			},
			parse: func(a []string) error { _, err := parseCommentWriteFlags(a, "comment create", false); return err },
		},
		{
			name:  "upgrade --version",
			build: func(f string) []string { return []string{"--version", f} },
			parse: func(a []string) error { _, err := parseUpgradeFlags(a); return err },
		},
	}

	for _, tc := range cases {
		for _, sf := range safetyFlags {
			if err := tc.parse(tc.build(sf)); err == nil {
				t.Errorf("%s swallowed safety flag %q without error", tc.name, sf)
			}
		}
	}
}

// TestInvariantsTypoFlagsNeverBecomePositionalNames verifies that unknown flags
// like "--dryrun" or "--nmae" are rejected instead of silently becoming a task
// title, project name, folder name, or column name.
func TestInvariantsTypoFlagsNeverBecomePositionalNames(t *testing.T) {
	t.Parallel()
	typos := []string{"--dryrun", "--nmae", "--titl", "-z"}
	for _, typo := range typos {
		if _, err := parseTaskCreateFlags([]string{"--project", "inbox", typo}); err == nil {
			t.Errorf("task create accepted unknown flag %q as positional title", typo)
		}
		if _, err := parseProjectCreateFlags([]string{typo}); err == nil {
			t.Errorf("project create accepted unknown flag %q as positional name", typo)
		}
		if _, err := parseNamedCreateFlags([]string{typo}); err == nil {
			t.Errorf("folder create accepted unknown flag %q as positional name", typo)
		}
		if _, err := parseColumnCreateFlags([]string{"--project", "p1", typo}); err == nil {
			t.Errorf("column create accepted unknown flag %q as positional name", typo)
		}
	}
}

// TestInvariantsHelpNeverTriggersNetworkOrWrites verifies that passing --help or -h
// to any top-level or write subcommand exits 0 with zero network calls and no auth.
func TestInvariantsHelpNeverTriggersNetworkOrWrites(t *testing.T) {
	t.Setenv("DIDA_CONFIG_DIR", t.TempDir())
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	t.Setenv("DIDA_WEBAPI_BASE_URL", server.URL)
	t.Setenv("DIDA_OPENAPI_BASE_URL", server.URL)
	t.Setenv("DIDA365_MCP_URL", server.URL)

	invocations := [][]string{
		{"--help"},
		{"task", "--help"},
		{"task", "create", "--help"},
		{"task", "update", "--help"},
		{"task", "delete", "--help"},
		{"project", "--help"},
		{"folder", "--help"},
		{"tag", "--help"},
		{"comment", "--help"},
		{"column", "--help"},
		{"auth", "--help"},
		{"official", "--help"},
		{"openapi", "--help"},
		{"upgrade", "--help"},
		{"doctor", "--help"},
		{"schema", "--help"},
	}

	for _, args := range invocations {
		var stdout, stderr bytes.Buffer
		code := Run(args, "test-version", &stdout, &stderr)
		if code != 0 {
			t.Errorf("Run(%v) exit code = %d, want 0 (stderr=%s)", args, code, stderr.String())
		}
		if stdout.Len() == 0 {
			t.Errorf("Run(%v) produced empty help output", args)
		}
	}
	if hits != 0 {
		t.Fatalf("help invocations made %d unexpected network requests", hits)
	}
}

// TestInvariantsSchemaRegistryConsistent verifies structural invariants over the
// schema registry: unique IDs, non-empty required fields, destructive operations
// marked ConfirmationRequired + DryRun, and every JSON error/success envelope
// obeys the stable contract.
func TestInvariantsSchemaRegistryConsistent(t *testing.T) {
	t.Parallel()
	schemas := didaCommandSchemas()
	if len(schemas) == 0 {
		t.Fatal("didaCommandSchemas() returned empty list")
	}
	seen := map[string]bool{}
	for _, s := range schemas {
		if strings.TrimSpace(s.ID) == "" {
			t.Errorf("schema with empty ID: %+v", s)
		}
		if seen[s.ID] {
			t.Errorf("duplicate schema ID %q", s.ID)
		}
		seen[s.ID] = true
		if strings.TrimSpace(s.Command) == "" || !strings.HasPrefix(s.Command, "dida ") {
			t.Errorf("schema %q has invalid command example %q", s.ID, s.Command)
		}
		if s.Operation == "delete" {
			if !s.ConfirmationRequired {
				t.Errorf("delete schema %q must set ConfirmationRequired=true", s.ID)
			}
			if !s.DryRun {
				t.Errorf("delete schema %q must set DryRun=true", s.ID)
			}
		}
		if strings.Contains(s.Command, "--dry-run") && !s.DryRun {
			t.Errorf("schema %q command advertises --dry-run but DryRun=false", s.ID)
		}
		if strings.Contains(s.Command, "--yes") && !s.ConfirmationRequired && s.Operation != "write" {
			t.Errorf("schema %q command advertises --yes without ConfirmationRequired=true", s.ID)
		}
	}
}

// TestInvariantsSemverComparisonAlgebraicProperties checks antisymmetry,
// reflexivity, transitivity, and downgrade-protection properties of compareSemver
// and isNewer over randomized semver triples.
func TestInvariantsSemverComparisonAlgebraicProperties(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(20261129))
	randVer := func() string {
		prefix := ""
		if rng.Intn(2) == 0 {
			prefix = "v"
		}
		return fmt.Sprintf("%s%d.%d.%d", prefix, rng.Intn(5), rng.Intn(20), rng.Intn(30))
	}

	for i := 0; i < 300; i++ {
		a, b, c := randVer(), randVer(), randVer()
		na, nb, nc := normalizeVersion(a), normalizeVersion(b), normalizeVersion(c)

		// Reflexivity
		if compareSemver(na, na) != 0 {
			t.Fatalf("non-reflexive compareSemver(%q, %q)", na, na)
		}
		if isNewer(a, a) {
			t.Fatalf("isNewer(%q, %q) = true, want false", a, a)
		}
		// Antisymmetry
		ab := compareSemver(na, nb)
		ba := compareSemver(nb, na)
		if ab != -ba {
			t.Fatalf("antisymmetry violated for (%q, %q): %d vs %d", a, b, ab, ba)
		}
		// Never both newer
		if isNewer(a, b) && isNewer(b, a) {
			t.Fatalf("both isNewer(%q, %q) and isNewer(%q, %q) are true", a, b, b, a)
		}
		// Transitivity
		bc := compareSemver(nb, nc)
		ac := compareSemver(na, nc)
		if ab > 0 && bc > 0 && ac <= 0 {
			t.Fatalf("transitivity violated: %q > %q > %q but compare(%q,%q)=%d", a, b, c, a, c, ac)
		}
		if ab == 0 && bc == 0 && ac != 0 {
			t.Fatalf("equality transitivity violated: %q == %q == %q", a, b, c)
		}
	}
}

// TestInvariantsTimeAndReminderNormalizationIdempotent checks that normalized
// Dida wire timestamps and TRIGGER reminders are fixed points (f(f(x)) == f(x)).
func TestInvariantsTimeAndReminderNormalizationIdempotent(t *testing.T) {
	t.Parallel()
	timeInputs := []struct {
		in string
		tz string
	}{
		{"2026-12-07T09:00:00+08:00", "Asia/Shanghai"},
		{"2026-12-07 09:00", "Asia/Shanghai"},
		{"2026-12-07", "UTC"},
		{"2026-07-18T12:00:00.000+0000", "UTC"},
		{"2026-11-01T01:30:00-04:00", "America/New_York"},
		{"2026-11-01T01:30:00-05:00", "America/New_York"},
	}
	for _, tc := range timeInputs {
		once, err := normalizeTaskTimeStrict(tc.in, tc.tz)
		if err != nil {
			t.Fatalf("normalizeTaskTimeStrict(%q, %q) error: %v", tc.in, tc.tz, err)
		}
		twice, err := normalizeTaskTimeStrict(once, tc.tz)
		if err != nil {
			t.Fatalf("second normalizeTaskTimeStrict(%q, %q) error: %v", once, tc.tz, err)
		}
		if once != twice {
			t.Fatalf("normalizeTaskTimeStrict not idempotent: %q -> %q -> %q", tc.in, once, twice)
		}
	}

	// Invalid explicit timezone must always fail closed.
	for _, badTZ := range []string{"Mars/Olympus", "Invalid/Zone", "UTC+99"} {
		if _, err := normalizeTaskTimeStrict("2026-12-07 09:00", badTZ); err == nil {
			t.Fatalf("normalizeTaskTimeStrict accepted invalid timezone %q", badTZ)
		}
	}

	reminders := []string{"at-start", "0", "15m", "30min", "1h", "1h30m", "-45m", "TRIGGER:-PT15M", "TRIGGER:PT0S", "-PT1H"}
	for _, r := range reminders {
		once, err := normalizeReminder(r)
		if err != nil {
			t.Fatalf("normalizeReminder(%q) error: %v", r, err)
		}
		twice, err := normalizeReminder(once)
		if err != nil {
			t.Fatalf("second normalizeReminder(%q) error: %v", once, err)
		}
		if once != twice {
			t.Fatalf("normalizeReminder not idempotent: %q -> %q -> %q", r, once, twice)
		}
	}
}

// TestInvariantsJSONEnvelopeSingleValidObject verifies that error outputs with
// --json always emit exactly one valid JSON envelope with ok=false and write
// nothing to stderr.
func TestInvariantsJSONEnvelopeSingleValidObject(t *testing.T) {
	t.Setenv("DIDA_CONFIG_DIR", t.TempDir())
	failingCommands := [][]string{
		{"--json"},
		{"unknown-cmd", "--json"},
		{"task", "create", "--project", "inbox", "--title", "--dry-run", "--json"},
		{"task", "delete", "t1", "--project", "p1", "--json"},
		{"project", "delete", "p1", "--json"},
		{"comment", "delete", "--project", "p1", "--task", "t1", "--comment", "c1", "--json"},
		{"upgrade", "--version", "not-semver", "--json"},
		{"upgrade", "--bogus-flag", "--json"},
	}

	for _, args := range failingCommands {
		var stdout, stderr bytes.Buffer
		code := Run(args, "test-version", &stdout, &stderr)
		if code == 0 {
			t.Errorf("Run(%v) exited 0, expected non-zero", args)
			continue
		}
		if stderr.Len() != 0 {
			t.Errorf("Run(%v) wrote to stderr in --json mode: %q", args, stderr.String())
		}
		var env map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Errorf("Run(%v) invalid JSON stdout: %v\n%s", args, err, stdout.String())
			continue
		}
		if env["ok"] != false {
			t.Errorf("Run(%v) ok=%v, want false", args, env["ok"])
		}
		if _, ok := env["error"].(map[string]any); !ok {
			t.Errorf("Run(%v) missing error object: %s", args, stdout.String())
		}
	}
}

// TestInvariantsRetryAfterBounded prevents a malicious or buggy Retry-After
// header from stalling upgrade downloads indefinitely.
func TestInvariantsRetryAfterBounded(t *testing.T) {
	t.Parallel()
	if got := retryAfterDelay("999999"); got != maxRetryAfterDelay {
		t.Fatalf("retryAfterDelay(999999) = %v, want cap %v", got, maxRetryAfterDelay)
	}
	farFuture := time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat)
	if got := retryAfterDelay(farFuture); got != maxRetryAfterDelay {
		t.Fatalf("retryAfterDelay(farFuture) = %v, want cap %v", got, maxRetryAfterDelay)
	}
	if got := retryAfterDelay("-5"); got != 0 {
		t.Fatalf("retryAfterDelay(-5) = %v, want 0", got)
	}
}

// TestInvariantsCounterexamplesSealed turns every counterexample discovered
// during the invariant audit into a permanent regression test.
func TestInvariantsCounterexamplesSealed(t *testing.T) {
	t.Parallel()

	// 1. Official MCP --args-json null must never panic (was nil-map assignment panic).
	for _, bad := range []string{"null", "[]", "123", `"str"`} {
		if _, err := parseOfficialPayloadFlags([]string{"--args-json", bad}); err == nil {
			t.Errorf("parseOfficialPayloadFlags accepted non-object JSON %s", bad)
		}
	}

	// 2. normalizeReminder must reject garbage starting with P / TRIGGER:P.
	for _, bad := range []string{"pizza", "please remind me", "P", "-P", "PT", "-PT", "TRIGGER:pwned", "TRIGGER:PT"} {
		if got, err := normalizeReminder(bad); err == nil {
			t.Errorf("normalizeReminder(%q) = %q, want error", bad, got)
		}
	}

	// 3. raw get must reject path traversal, host injection, and unknown flag typos.
	for _, bad := range []string{"/../../oauth/authorize", "../../etc/passwd", "//evil.com/x", "https://evil.com/x", `/foo\bar`, "--bogus-flag"} {
		if p, _, err := parseRawGetArgs([]string{bad}); err == nil {
			t.Errorf("parseRawGetArgs(%q) = %q, want error", bad, p)
		}
	}

	// 4. closed list must reject inverted --from > --to and flag-swallowing.
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if _, err := parseClosedListFlags([]string{"--from", "2026-12-10", "--to", "2026-12-01"}, now); err == nil {
		t.Errorf("parseClosedListFlags accepted --from > --to")
	}
	if _, err := parseClosedListFlags([]string{"--project", "--from"}, now); err == nil {
		t.Errorf("parseClosedListFlags swallowed --from as --project id")
	}

	// 5. search all and task search must reject unknown flags instead of treating them as query text.
	if _, _, _, err := parseSearchAllFlags([]string{"--bogus-flag"}); err == nil {
		t.Errorf("parseSearchAllFlags treated --bogus-flag as query")
	}
	if _, _, _, err := parseSearchFlags([]string{"--bogus-flag"}); err == nil {
		t.Errorf("parseSearchFlags treated --bogus-flag as query")
	}

	// 6. attachment download must reject flag-swallowing and missing IDs.
	if _, err := parseAttachmentDownloadFlags([]string{"--project", "--task", "t1", "--attachment", "a1", "--output", "out.bin"}); err == nil {
		t.Errorf("parseAttachmentDownloadFlags swallowed --task as project id")
	}
	if _, err := parseAttachmentDownloadFlags([]string{"--project", "p1", "--task", "t1", "--attachment", "a1", "--output", "--force"}); err == nil {
		t.Errorf("parseAttachmentDownloadFlags swallowed --force as output path")
	}

	// 7. OAuth callback normalization must reject non-loopback --host and out-of-range ports,
	//    and validateOpenAPICallback must reject empty expectedState.
	if _, _, _, err := normalizeOpenAPICallback("", "0.0.0.0", 17890); err == nil {
		t.Errorf("normalizeOpenAPICallback accepted non-loopback --host 0.0.0.0")
	}
	if _, _, _, err := normalizeOpenAPICallback("http://127.0.0.1:99999/callback", "127.0.0.1", 17890); err == nil {
		t.Errorf("normalizeOpenAPICallback accepted port 99999")
	}
	if err := validateOpenAPICallback("", "code123", ""); err == nil {
		t.Errorf("validateOpenAPICallback accepted empty expectedState")
	}
	if s1, s2 := newOAuthState(), newOAuthState(); len(s1) < 32 || s1 == s2 {
		t.Errorf("newOAuthState() weak or non-unique: %q / %q", s1, s2)
	}

	// 8. normalizeWebReminderObjects must generate ID when reminder object has missing/nil id.
	normalized := normalizeWebReminderObjects([]any{map[string]any{"trigger": "TRIGGER:PT0S"}}, false)
	if len(normalized) != 1 {
		t.Fatalf("normalizeWebReminderObjects len = %d, want 1", len(normalized))
	}
	obj := normalized[0].(map[string]any)
	if id, _ := obj["id"].(string); strings.TrimSpace(id) == "" || id == "<nil>" {
		t.Errorf("normalizeWebReminderObjects left invalid id %v", obj["id"])
	}

	// 9. Empty quadrant buckets must serialize as [] rather than null.
	buckets := orderedQuadrants(buildQuadrants(nil))
	rawJSON, err := json.Marshal(buckets)
	if err != nil {
		t.Fatalf("marshal empty quadrants: %v", err)
	}
	if strings.Contains(string(rawJSON), `"tasks":null`) {
		t.Errorf("empty quadrant serialized tasks as null: %s", rawJSON)
	}

	// 10. Install method detection covers Homebrew, Scoop, WinGet, npm, and standalone.
	if m, _ := detectInstallMethod("/opt/homebrew/Cellar/dida/0.2.10/bin/dida"); m != "homebrew" {
		t.Errorf("detectInstallMethod homebrew = %q", m)
	}
	if m, _ := detectInstallMethod(`/pkg/scoop/apps/dida/current/dida.exe`); m != "scoop" {
		t.Errorf("detectInstallMethod scoop = %q", m)
	}
	if m, _ := detectInstallMethod(`/pkg/npm/node_modules/@delicious233/dida-cli/bin/dida.exe`); m != "npm" {
		t.Errorf("detectInstallMethod npm = %q", m)
	}
	if m, _ := detectInstallMethod(`/usr/local/bin/dida`); m != "standalone" {
		t.Errorf("detectInstallMethod standalone = %q", m)
	}
}
