package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DeliciousBuding/dida-cli/internal/auth"
	"github.com/DeliciousBuding/dida-cli/internal/identity"
	"github.com/DeliciousBuding/dida-cli/internal/openapi"
)

func setupMockWebAPIConfig(t *testing.T, serverURL string, cookieToken string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DIDA_CONFIG_DIR", dir)
	t.Setenv("DIDA_WEBAPI_BASE_URL", serverURL)
	t.Setenv("DIDA_ALLOW_CROSS_ACCOUNT", "")
	t.Setenv("DIDA365_OPENAPI_TOKEN", "")
	if cookieToken != "" {
		if _, err := auth.SaveCookieToken(cookieToken); err != nil {
			t.Fatalf("SaveCookieToken: %v", err)
		}
	}
	return dir
}

func sampleWeeklySyncPayload() map[string]any {
	return map[string]any{
		"inboxId": "inbox-real-1",
		"projectProfiles": []map[string]any{
			{"id": "p1", "name": "Work"},
		},
		"syncTaskBean": map[string]any{
			"update": []map[string]any{
				{
					"id":         "rec-1",
					"projectId":  "p1",
					"title":      "Weekly sync",
					"content":    "agenda notes",
					"isAllDay":   false,
					"startDate":  "2026-12-07T01:00:00.000+0000", // 09:00 +08:00 Monday
					"dueDate":    "2026-12-07T02:00:00.000+0000", // 10:00 +08:00 Monday
					"timeZone":   "Asia/Shanghai",
					"repeatFlag": "RRULE:FREQ=WEEKLY;WKST=MO;INTERVAL=1;BYDAY=MO",
					"repeatFrom": "0",
					"exDate":     []string{"20261214"},
					"priority":   3,
					"tags":       []string{"team"},
					"status":     0,
					"deleted":    0,
					"etag":       "etag-orig",
				},
				{
					"id":        "plain-1",
					"projectId": "p1",
					"title":     "One-off task",
					"startDate": "2026-12-07T01:00:00.000+0000",
					"dueDate":   "2026-12-07T02:00:00.000+0000",
					"timeZone":  "Asia/Shanghai",
					"status":    0,
					"deleted":   0,
				},
				{
					"id":         "comp-1",
					"projectId":  "p1",
					"title":      "Completion-based repeat",
					"startDate":  "2026-12-07T01:00:00.000+0000",
					"dueDate":    "2026-12-07T02:00:00.000+0000",
					"timeZone":   "Asia/Shanghai",
					"repeatFlag": "RRULE:FREQ=DAILY;INTERVAL=3",
					"repeatFrom": "2",
					"status":     0,
					"deleted":    0,
				},
				{
					"id":         "erule-1",
					"projectId":  "p1",
					"title":      "Forgetting curve repeat",
					"startDate":  "2026-12-07T01:00:00.000+0000",
					"dueDate":    "2026-12-07T02:00:00.000+0000",
					"timeZone":   "Asia/Shanghai",
					"repeatFlag": "ERULE:NAME=FORGETTING;CYCLE=1",
					"repeatFrom": "0",
					"status":     0,
					"deleted":    0,
				},
			},
		},
	}
}

func TestTaskUpdateSingleOccurrenceCurrentAndFutureDryRunAndExecute(t *testing.T) {
	var batchRequests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/check/0":
			_ = json.NewEncoder(w).Encode(sampleWeeklySyncPayload())
		case r.Method == http.MethodPost && r.URL.Path == "/batch/task":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode batch/task: %v", err)
			}
			batchRequests = append(batchRequests, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"id2etag": map[string]any{"rec-1": "new-etag"}, "id2error": map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	setupMockWebAPIConfig(t, server.URL, "cookie-token-1")

	// 1. Dry-run for CURRENT occurrence (2026-12-07): 20261214 is already excluded, so series must advance to 2026-12-21!
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"task", "update", "rec-1",
		"--project", "p1",
		"--occurrence", "2026-12-07T09:00:00+08:00",
		"--start", "2026-12-08T10:00:00+08:00",
		"--due", "2026-12-08T11:00:00+08:00",
		"--dry-run", "--json",
	}, "test-version", &stdout, &stderr)
	if code != 0 {
		t.Fatalf("dry-run current code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if len(batchRequests) != 0 {
		t.Fatalf("dry-run sent %d batch/task writes, want 0", len(batchRequests))
	}
	var env map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("json: %v", err)
	}
	data := env["data"].(map[string]any)
	plan := data["payload"].(map[string]any)
	if plan["seriesAction"] != "advance_series_head" {
		t.Fatalf("seriesAction = %v, want advance_series_head", plan["seriesAction"])
	}
	if plan["nextSeriesStart"] != "2026-12-21T01:00:00.000+0000" {
		t.Fatalf("nextSeriesStart = %v, want 2026-12-21T01:00:00.000+0000", plan["nextSeriesStart"])
	}
	batch := plan["batchPayload"].(map[string]any)
	upd := batch["update"].([]any)[0].(map[string]any)
	add := batch["add"].([]any)[0].(map[string]any)
	if upd["startDate"] != "2026-12-21T01:00:00.000+0000" || upd["dueDate"] != "2026-12-21T02:00:00.000+0000" {
		t.Fatalf("updated series dates = %v / %v", upd["startDate"], upd["dueDate"])
	}
	if upd["content"] != "agenda notes" {
		t.Fatalf("series update lost existing content: %#v", upd)
	}
	if _, hasEtag := upd["etag"]; hasEtag {
		t.Fatalf("series update should strip server-managed etag")
	}
	if add["repeatTaskId"] != "rec-1" {
		t.Fatalf("exception repeatTaskId = %v, want rec-1", add["repeatTaskId"])
	}
	if _, hasRepeat := add["repeatFlag"]; hasRepeat {
		t.Fatalf("exception must not carry repeatFlag: %#v", add)
	}
	if add["startDate"] != "2026-12-08T02:00:00.000+0000" || add["dueDate"] != "2026-12-08T03:00:00.000+0000" {
		t.Fatalf("exception dates = %v / %v", add["startDate"], add["dueDate"])
	}

	// 2. Execute for FUTURE occurrence (2026-12-21 -> 2026-12-22 10:00-11:00): must append exDate 20261221
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{
		"task", "update", "rec-1",
		"--project", "p1",
		"--occurrence", "2026-12-21T09:00:00+08:00",
		"--start", "2026-12-22T10:00:00+08:00",
		"--json",
	}, "test-version", &stdout, &stderr)
	if code != 0 {
		t.Fatalf("execute future code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if len(batchRequests) != 1 {
		t.Fatalf("batchRequests = %d, want 1", len(batchRequests))
	}
	req := batchRequests[0]
	reqUpd := req["update"].([]any)[0].(map[string]any)
	reqAdd := req["add"].([]any)[0].(map[string]any)
	if reqUpd["startDate"] != "2026-12-07T01:00:00.000+0000" {
		t.Fatalf("future occurrence reschedule mutated series startDate: %v", reqUpd["startDate"])
	}
	exList := reqUpd["exDate"].([]any)
	if len(exList) != 2 || exList[0] != "20261214" || exList[1] != "20261221" {
		t.Fatalf("exDate = %#v, want [20261214 20261221]", exList)
	}
	// Duration (1h) should be preserved when only --start is passed!
	if reqAdd["startDate"] != "2026-12-22T02:00:00.000+0000" || reqAdd["dueDate"] != "2026-12-22T03:00:00.000+0000" {
		t.Fatalf("exception duration not preserved: start=%v due=%v", reqAdd["startDate"], reqAdd["dueDate"])
	}
}

func TestTaskUpdateSingleOccurrenceNeverFallsBackOnError(t *testing.T) {
	batchWrites := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/check/0":
			_ = json.NewEncoder(w).Encode(sampleWeeklySyncPayload())
		case r.Method == http.MethodPost && r.URL.Path == "/batch/task":
			batchWrites++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	setupMockWebAPIConfig(t, server.URL, "cookie-token-1")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "missing start and due",
			args: []string{"task", "update", "rec-1", "--project", "p1", "--occurrence", "2026-12-07T09:00:00+08:00", "--title", "Only title", "--json"},
			want: "--occurrence requires --start or --due",
		},
		{
			name: "combined with repeat-flag",
			args: []string{"task", "update", "rec-1", "--project", "p1", "--occurrence", "2026-12-07T09:00:00+08:00", "--start", "2026-12-08T10:00:00+08:00", "--repeat-flag", "RRULE:FREQ=DAILY", "--json"},
			want: "cannot be combined",
		},
		{
			name: "task not found",
			args: []string{"task", "update", "missing-id", "--project", "p1", "--occurrence", "2026-12-07T09:00:00+08:00", "--start", "2026-12-08T10:00:00+08:00", "--json"},
			want: "not found",
		},
		{
			name: "wrong project",
			args: []string{"task", "update", "rec-1", "--project", "other-proj", "--occurrence", "2026-12-07T09:00:00+08:00", "--start", "2026-12-08T10:00:00+08:00", "--json"},
			want: "belongs to project",
		},
		{
			name: "non-recurring task",
			args: []string{"task", "update", "plain-1", "--project", "p1", "--occurrence", "2026-12-07T09:00:00+08:00", "--start", "2026-12-08T10:00:00+08:00", "--json"},
			want: "not a recurring task",
		},
		{
			name: "completion-based repeat unsupported",
			args: []string{"task", "update", "comp-1", "--project", "p1", "--occurrence", "2026-12-07T09:00:00+08:00", "--start", "2026-12-08T10:00:00+08:00", "--json"},
			want: "repeatFrom=2",
		},
		{
			name: "forgetting curve ERULE unsupported",
			args: []string{"task", "update", "erule-1", "--project", "p1", "--occurrence", "2026-12-07T09:00:00+08:00", "--start", "2026-12-08T10:00:00+08:00", "--json"},
			want: "forgetting-curve",
		},
		{
			name: "already excluded occurrence",
			args: []string{"task", "update", "rec-1", "--project", "p1", "--occurrence", "2026-12-14T09:00:00+08:00", "--start", "2026-12-15T10:00:00+08:00", "--json"},
			want: "already excluded",
		},
		{
			name: "non-matching weekday",
			args: []string{"task", "update", "rec-1", "--project", "p1", "--occurrence", "2026-12-08T09:00:00+08:00", "--start", "2026-12-09T10:00:00+08:00", "--json"},
			want: "does not match repeat rule",
		},
		{
			name: "due before start",
			args: []string{"task", "update", "rec-1", "--project", "p1", "--occurrence", "2026-12-21T09:00:00+08:00", "--start", "2026-12-22T12:00:00+08:00", "--due", "2026-12-22T11:00:00+08:00", "--json"},
			want: "cannot be earlier",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(tc.args, "test-version", &stdout, &stderr)
			if code != 1 {
				t.Fatalf("code = %d, want 1; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.want) {
				t.Fatalf("stdout = %s, want %q", stdout.String(), tc.want)
			}
		})
	}
	if batchWrites != 0 {
		t.Fatalf("failed single-occurrence calls triggered %d /batch/task writes, want 0", batchWrites)
	}
}

func TestSafetyFlagsNotSwallowedAsTaskValues(t *testing.T) {
	httpHits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	setupMockWebAPIConfig(t, server.URL, "cookie-token-1")

	cases := [][]string{
		{"task", "create", "--project", "p1", "--title", "--dry-run", "--json"},
		{"task", "update", "t1", "--project", "p1", "--title", "--dry-run", "--json"},
		{"task", "update", "t1", "--project", "p1", "--occurrence", "--dry-run", "--json"},
		{"task", "update", "t1", "--project", "p1", "--occurrence", "   ", "--start", "2026-12-08", "--dry-run", "--json"},
		{"task", "update", "t1", "--project", "p1", "--title", "--occurrence", "2026-12-07", "--start", "2026-12-08", "--dry-run", "--json"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := Run(args, "test-version", &stdout, &stderr)
		if code != 1 {
			t.Fatalf("Run(%v) code = %d, want 1; stdout=%s", args, code, stdout.String())
		}
		var env map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		errObj := env["error"].(map[string]any)
		if errObj["type"] != "validation" {
			t.Fatalf("Run(%v) error.type = %v, want validation", args, errObj["type"])
		}
	}
	if httpHits != 0 {
		t.Fatalf("validation failures sent %d HTTP requests, want 0", httpHits)
	}
}

func TestTaskUpdateOmitsDefaultTimeZoneAndRejectsInvalidTimeZone(t *testing.T) {
	// 1. Title-only update must not inject timeZone
	var stdout, stderr bytes.Buffer
	code := Run([]string{"task", "update", "t1", "--project", "p1", "--title", "Renamed", "--dry-run", "--json"}, "test-version", &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var env map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("json: %v", err)
	}
	task := env["data"].(map[string]any)["payload"].(map[string]any)["update"].([]any)[0].(map[string]any)
	if _, hasTZ := task["timeZone"]; hasTZ {
		t.Fatalf("title-only task update unexpectedly included timeZone: %#v", task)
	}

	// 2. Invalid explicit timezone must fail validation
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"task", "update", "t1", "--project", "p1", "--start", "2026-12-08 10:00", "--timezone", "Invalid/Zone", "--dry-run", "--json"}, "test-version", &stdout, &stderr)
	if code != 1 {
		t.Fatalf("invalid tz code=%d, want 1; stdout=%s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "invalid timezone") {
		t.Fatalf("stdout = %s, want invalid timezone", stdout.String())
	}
}

func TestCoordinatedRemindersCredentialBindingEnvTokenAndPartialFailure(t *testing.T) {
	webHits := 0
	oaFail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/batch/task":
			webHits++
			_ = json.NewEncoder(w).Encode(map[string]any{"id2etag": map[string]any{"t1": "e1"}, "id2error": map[string]any{}})
		case strings.HasPrefix(r.URL.Path, "/task/"):
			if oaFail {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("openapi down"))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "t1", "reminders": []string{"TRIGGER:-PT30M"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	dir := setupMockWebAPIConfig(t, server.URL, "cookie-token-A")
	t.Setenv("DIDA_OPENAPI_BASE_URL", server.URL)
	t.Setenv("DIDA365_OPENAPI_TOKEN", "env-oa-token-A")

	// Seed verified identity bound to cookie-token-A + env-oa-token-A.
	store := &identity.Store{Channels: map[string]identity.ChannelIdentity{
		identity.ChannelWebAPI: {
			Channel:   identity.ChannelWebAPI,
			UserID:    "u1",
			ProjectFP: "fp-same",
			CredFP:    identity.CredentialFingerprint("cookie-token-A"),
		},
		identity.ChannelOpenAPI: {
			Channel:   identity.ChannelOpenAPI,
			UserID:    "u1",
			ProjectFP: "fp-same",
			CredFP:    identity.CredentialFingerprint("env-oa-token-A"),
		},
	}}
	if err := store.Save(); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	_ = dir

	// 1. Env OpenAPI token succeeds with matching bound identity.
	var stdout, stderr bytes.Buffer
	code := Run([]string{"task", "create", "--id", "t1", "--project", "p1", "--title", "Remind me", "--start", "2026-12-08T10:00:00+08:00", "--reminder", "30m", "--json"}, "test-version", &stdout, &stderr)
	if code != 0 {
		t.Fatalf("env token coordinated write code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var env map[string]any
	_ = json.Unmarshal(stdout.Bytes(), &env)
	if env["data"].(map[string]any)["remindersApplied"] == nil {
		t.Fatalf("expected remindersApplied on success: %s", stdout.String())
	}

	// 2. Partial failure (Web succeeds, OpenAPI fails): remindersApplied must be omitted.
	oaFail = true
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"task", "create", "--id", "t1", "--project", "p1", "--title", "Remind me", "--start", "2026-12-08T10:00:00+08:00", "--reminder", "30m", "--json"}, "test-version", &stdout, &stderr)
	if code != 1 {
		t.Fatalf("partial failure code=%d, want 1; stdout=%s", code, stdout.String())
	}
	env = map[string]any{}
	_ = json.Unmarshal(stdout.Bytes(), &env)
	if env["ok"] != false {
		t.Fatalf("partial failure ok=%v, want false", env["ok"])
	}
	if _, hasApplied := env["data"].(map[string]any)["remindersApplied"]; hasApplied {
		t.Fatalf("partial failure must NOT set remindersApplied: %s", stdout.String())
	}

	// 3. Credential changed after verify: must fail identity guard BEFORE Web write executes!
	oaFail = false
	hitsBefore := webHits
	t.Setenv("DIDA365_OPENAPI_TOKEN", "env-oa-token-DIFFERENT")
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{"task", "create", "--id", "t1", "--project", "p1", "--title", "Remind me", "--start", "2026-12-08T10:00:00+08:00", "--reminder", "30m", "--json"}, "test-version", &stdout, &stderr)
	if code != 1 {
		t.Fatalf("changed credential code=%d, want 1; stdout=%s", code, stdout.String())
	}
	if !strings.Contains(stdout.String(), "credential changed") {
		t.Fatalf("stdout = %s, want credential changed error", stdout.String())
	}
	if webHits != hitsBefore {
		t.Fatalf("changed credential still executed Web write (%d -> %d)", hitsBefore, webHits)
	}
	_ = openapi.TokenStatus()
}

func TestSingleOccurrenceDSTAllDayRemindersInboxAliasAndWebId2Error(t *testing.T) {
	nyAllDaySync := map[string]any{
		"inboxId": "inbox-real-99",
		"projectProfiles": []map[string]any{
			{"id": "inbox-real-99", "name": "Inbox"},
		},
		"syncTaskBean": map[string]any{
			"update": []map[string]any{
				{
					"id":         "allday-dst",
					"projectId":  "inbox", // logical alias stored on task
					"title":      "All-day NY DST",
					"isAllDay":   true,
					"startDate":  "2027-03-13T05:00:00.000+0000", // 2027-03-13 00:00 EST
					"dueDate":    "2027-03-14T05:00:00.000+0000", // 2027-03-14 00:00 EST (1 calendar day)
					"timeZone":   "America/New_York",
					"repeatFlag": "RRULE:FREQ=DAILY;INTERVAL=1",
					"repeatFrom": "0",
					"reminders":  []any{"TRIGGER:-PT30M"},
					"status":     0,
					"deleted":    0,
				},
				{
					"id":         "nodue-1",
					"projectId":  "inbox-real-99",
					"title":      "No due date",
					"isAllDay":   false,
					"startDate":  "2026-12-07T01:00:00.000+0000",
					"timeZone":   "Asia/Shanghai",
					"repeatFlag": "RRULE:FREQ=DAILY;INTERVAL=1",
					"repeatFrom": "0",
					"status":     0,
					"deleted":    0,
				},
			},
		},
	}

	oaHits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/batch/check/0":
			_ = json.NewEncoder(w).Encode(nyAllDaySync)
		case r.Method == http.MethodPost && r.URL.Path == "/batch/task":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id2etag":  map[string]any{},
				"id2error": map[string]any{"t-rej": "rejected"},
			})
		case strings.HasPrefix(r.URL.Path, "/task/"):
			oaHits++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "t-rej"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	setupMockWebAPIConfig(t, server.URL, "cookie-tok-1")
	t.Setenv("DIDA_OPENAPI_BASE_URL", server.URL)
	t.Setenv("DIDA365_OPENAPI_TOKEN", "fake-oa-tok-1")

	// 1. All-day NY DST + inbox alias + string-array reminders normalized to Web reminder objects
	var stdout, stderr bytes.Buffer
	code := Run([]string{
		"task", "update", "allday-dst",
		"--project", "inbox",
		"--occurrence", "2027-03-13",
		"--start", "2027-03-14",
		"--dry-run", "--json",
	}, "test-version", &stdout, &stderr)
	if code != 0 {
		t.Fatalf("allday-dst dry-run code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var env map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("json: %v", err)
	}
	batch := env["data"].(map[string]any)["payload"].(map[string]any)["batchPayload"].(map[string]any)
	upd := batch["update"].([]any)[0].(map[string]any)
	add := batch["add"].([]any)[0].(map[string]any)
	// 2027-03-14 00:00 EST -> 05:00Z; 2027-03-15 00:00 EDT -> 04:00Z (midnight preserved across 23h DST day!)
	if upd["startDate"] != "2027-03-14T05:00:00.000+0000" || upd["dueDate"] != "2027-03-15T04:00:00.000+0000" {
		t.Fatalf("all-day DST series advance = %v / %v", upd["startDate"], upd["dueDate"])
	}
	if add["startDate"] != "2027-03-14T05:00:00.000+0000" || add["dueDate"] != "2027-03-15T04:00:00.000+0000" {
		t.Fatalf("all-day DST exception = %v / %v", add["startDate"], add["dueDate"])
	}
	// String-array reminders converted to Web object form on both series and detached exception
	for _, label := range []struct {
		name string
		obj  map[string]any
	}{{"update", upd}, {"add", add}} {
		rems, ok := label.obj["reminders"].([]any)
		if !ok || len(rems) != 1 {
			t.Fatalf("%s reminders = %#v, want 1 object", label.name, label.obj["reminders"])
		}
		remObj, ok := rems[0].(map[string]any)
		if !ok || remObj["trigger"] != "TRIGGER:-PT30M" || remObj["id"] == "" {
			t.Fatalf("%s reminder entry = %#v, want {id, trigger}", label.name, rems[0])
		}
	}

	// 2. Task without dueDate + only --start must not synthesize dueDate
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{
		"task", "update", "nodue-1",
		"--project", "inbox",
		"--occurrence", "2026-12-07T09:00:00+08:00",
		"--start", "2026-12-08T10:00:00+08:00",
		"--dry-run", "--json",
	}, "test-version", &stdout, &stderr)
	if code != 0 {
		t.Fatalf("nodue-1 dry-run code=%d stdout=%s", code, stdout.String())
	}
	env = map[string]any{}
	_ = json.Unmarshal(stdout.Bytes(), &env)
	addNoDue := env["data"].(map[string]any)["payload"].(map[string]any)["batchPayload"].(map[string]any)["add"].([]any)[0].(map[string]any)
	if _, hasDue := addNoDue["dueDate"]; hasDue {
		t.Fatalf("expected dueDate to remain absent when original task had no dueDate: %#v", addNoDue)
	}

	// 3. Regular coordinated reminder write must abort and NOT call OpenAPI when Web returns id2error
	store := &identity.Store{Channels: map[string]identity.ChannelIdentity{
		identity.ChannelWebAPI: {
			Channel:   identity.ChannelWebAPI,
			UserID:    "u1",
			ProjectFP: "fp-same",
			CredFP:    identity.CredentialFingerprint("cookie-tok-1"),
		},
		identity.ChannelOpenAPI: {
			Channel:   identity.ChannelOpenAPI,
			UserID:    "u1",
			ProjectFP: "fp-same",
			CredFP:    identity.CredentialFingerprint("fake-oa-tok-1"),
		},
	}}
	if err := store.Save(); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Run([]string{
		"task", "update", "t-rej",
		"--project", "inbox-real-99",
		"--title", "new",
		"--reminder", "30m",
		"--json",
	}, "test-version", &stdout, &stderr)
	if code != 1 {
		t.Fatalf("Web id2error code=%d, want 1; stdout=%s", code, stdout.String())
	}
	if oaHits != 0 {
		t.Fatalf("OpenAPI was called %d times after Web id2error, want 0", oaHits)
	}
}
