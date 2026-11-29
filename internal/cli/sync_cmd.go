package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/model"
	"github.com/DeliciousBuding/dida-cli/internal/webapi"
)

func runSync(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printSyncHelp(stdout)
		return 0
	}
	if args[0] == "checkpoint" {
		if len(args) != 2 {
			return failTyped("sync checkpoint", "validation", "usage: dida sync checkpoint <checkpoint>", "run: dida sync --help", jsonOut, stdout, stderr)
		}
		checkpoint, err := parseInt64Strict(args[1])
		if err != nil || checkpoint < 0 {
			return failTyped("sync checkpoint", "validation", "checkpoint must be a non-negative integer", "run: dida sync all --json to get latest checkpoint", jsonOut, stdout, stderr)
		}
		return runSyncCheckpoint(checkpoint, jsonOut, stdout, stderr)
	}
	if args[0] != "all" {
		return fail("sync", fmt.Sprintf("unknown sync command %q", args[0]), jsonOut, stdout, stderr)
	}
	payload, err := loadFreshSyncPayload()
	if err != nil {
		return fail("sync all", err.Error(), jsonOut, stdout, stderr)
	}
	data := model.BuildSyncView(payload.InboxID, payload.Projects, payload.Tasks, payload.ProjectGroups, payload.Tags, payload.Filters, time.Now())
	meta := map[string]any{"checkpoint": payload.CheckPoint}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "sync all", Meta: meta, Data: data})
	}
	fmt.Fprintln(stdout, "Sync complete")
	fmt.Fprintf(stdout, "Tasks: %d\n", data.Counts["tasks"])
	fmt.Fprintf(stdout, "Projects: %d\n", data.Counts["projects"])
	fmt.Fprintf(stdout, "Project groups: %d\n", data.Counts["projectGroups"])
	fmt.Fprintf(stdout, "Tags: %d\n", data.Counts["tags"])
	return 0
}

func runSyncCheckpoint(checkpoint int64, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	result, err := executeRead(func(ctx context.Context, client *webapi.Client) (any, error) {
		return client.SyncSince(ctx, checkpoint)
	})
	if err != nil {
		return fail("sync checkpoint", err.Error(), jsonOut, stdout, stderr)
	}
	payload := syncPayloadValue(result)
	data := model.BuildSyncView(payload.InboxID, payload.Projects, payload.Tasks, payload.ProjectGroups, payload.Tags, payload.Filters, time.Now())
	meta := map[string]any{
		"requestedCheckpoint": checkpoint,
		"checkpoint":          payload.CheckPoint,
		"checks":              len(payload.Checks),
		"filters":             len(payload.Filters),
	}
	deltas := map[string]any{
		"taskAdds":      payload.TaskAdds,
		"taskUpdates":   payload.TaskUpdates,
		"taskDeletes":   payload.TaskDeletes,
		"syncOrder":     payload.SyncOrder,
		"syncTaskOrder": payload.SyncTaskOrder,
		"reminders":     payload.Reminders,
	}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "sync checkpoint", Meta: meta, Data: map[string]any{"view": data, "deltas": deltas}})
	}
	fmt.Fprintf(stdout, "Checkpoint: %d\n", payload.CheckPoint)
	fmt.Fprintf(stdout, "Tasks: %d\n", data.Counts["tasks"])
	fmt.Fprintf(stdout, "Projects: %d\n", data.Counts["projects"])
	return 0
}

func runSettings(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printSettingsHelp(stdout)
		return 0
	}
	if args[0] != "get" {
		return fail("settings", fmt.Sprintf("unknown settings command %q", args[0]), jsonOut, stdout, stderr)
	}
	includeWeb, err := parseSettingsGetFlags(args[1:])
	if err != nil {
		return failTyped("settings get", "validation", err.Error(), "run: dida settings --help", jsonOut, stdout, stderr)
	}
	result, err := executeRead(func(ctx context.Context, client *webapi.Client) (any, error) {
		return client.Settings(ctx, includeWeb)
	})
	if err != nil {
		return fail("settings get", err.Error(), jsonOut, stdout, stderr)
	}
	settings := result.(map[string]any)
	data := map[string]any{
		"settings": settings,
	}
	meta := map[string]any{
		"includeWeb": includeWeb,
		"count":      len(settings),
		"timeZone":   settings["timeZone"],
		"locale":     settings["locale"],
	}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "settings get", Meta: meta, Data: data})
	}
	fmt.Fprintf(stdout, "Settings: %d keys\n", len(settings))
	fmt.Fprintf(stdout, "Timezone: %v\n", settings["timeZone"])
	fmt.Fprintf(stdout, "Locale: %v\n", settings["locale"])
	return 0
}

func parseSettingsGetFlags(args []string) (bool, error) {
	includeWeb := false
	for _, arg := range args {
		if arg == "--include-web" {
			includeWeb = true
			continue
		}
		return false, fmt.Errorf("unknown flag %q", arg)
	}
	return includeWeb, nil
}

func loadSyncView() (model.SyncView, error) {
	payload, err := loadFullSyncPayload()
	if err != nil {
		return model.SyncView{}, fmt.Errorf("%w", err)
	}
	return model.BuildSyncView(payload.InboxID, payload.Projects, payload.Tasks, payload.ProjectGroups, payload.Tags, payload.Filters, time.Now()), nil
}

// loadFullSyncPayload returns the account sync payload, using the short-TTL
// credential-fingerprinted local snapshot cache when fresh and warming it on
// miss. Commands that must bypass the cache (sync all, doctor --verify,
// single-occurrence updates) call loadFreshSyncPayload or client.FullSync directly.
func loadFullSyncPayload() (webapi.SyncPayload, error) {
	return loadSyncPayloadWithCache(true)
}

func loadFreshSyncPayload() (webapi.SyncPayload, error) {
	return loadSyncPayloadWithCache(false)
}

func loadSyncPayloadWithCache(allowCache bool) (webapi.SyncPayload, error) {
	var out webapi.SyncPayload
	_, err := executeRead(func(ctx context.Context, client *webapi.Client) (any, error) {
		credFP, baseURL := syncCacheKey(client)
		ttl := syncCacheTTL()
		now := time.Now()
		if allowCache && ttl > 0 {
			if cached, ok := loadCachedSyncPayload(credFP, baseURL, ttl, now); ok {
				out = cached
				return cached, nil
			}
		}
		payload, err := client.FullSync(ctx)
		if err != nil {
			return nil, err
		}
		out = syncPayloadValue(payload)
		if ttl > 0 {
			saveCachedSyncPayload(credFP, baseURL, out, now)
		}
		return out, nil
	})
	if err != nil {
		return webapi.SyncPayload{}, err
	}
	return out, nil
}

func syncPayloadValue(value any) webapi.SyncPayload {
	switch payload := value.(type) {
	case webapi.SyncPayload:
		return payload
	case *webapi.SyncPayload:
		if payload != nil {
			return *payload
		}
	}
	return webapi.SyncPayload{}
}
