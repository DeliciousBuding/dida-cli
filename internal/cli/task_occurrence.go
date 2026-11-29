package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/auth"
	"github.com/DeliciousBuding/dida-cli/internal/identity"
	"github.com/DeliciousBuding/dida-cli/internal/model"
	"github.com/DeliciousBuding/dida-cli/internal/openapi"
	"github.com/DeliciousBuding/dida-cli/internal/webapi"
)

// serverManagedTaskKeys are stripped before resubmitting a cloned raw task object
// to POST /batch/task, matching the Dida web client's serializer (y.jzr / ha).
var serverManagedTaskKeys = []string{
	"etag",
	"modifiedTime",
	"createdTime",
	"creator",
	"sortOrder",
	"deleted",
	"childIds",
	"completedTime",
	"completedUserId",
	"commentCount",
	"attendId",
	"remindTime",
	"isDirty",
	"isNew",
	"syncStatus",
	"serverStartDate",
	"serverDueDate",
}

// singleOccurrencePlan holds the verified atomic /batch/task mutation plan for
// rescheduling a single occurrence ("only this cycle") of a recurring task.
type singleOccurrencePlan struct {
	SeriesTaskID      string
	ProjectID         string
	ExceptionTaskID   string
	OccurrenceStart   string
	ExDateKey         string
	SeriesAction      string // "advance_series_head" or "append_exdate"
	NextSeriesStart   string
	SeriesUpdate      map[string]any
	ExceptionAdd      map[string]any
	BatchPayload      map[string]any
	RequestedReminder []string
}

// validateSingleOccurrenceFlags checks flag combinations that are invalid or
// unsafe when --occurrence is provided, before any network call.
func validateSingleOccurrenceFlags(opts taskUpdateOptions) error {
	if !opts.HasOccurrence {
		return nil
	}
	if strings.TrimSpace(opts.Occurrence) == "" {
		return fmt.Errorf("--occurrence requires a non-empty occurrence date/time")
	}
	if opts.Repeat != "" || opts.RepeatFrom != "" || opts.RepeatFlag != "" {
		return fmt.Errorf("--occurrence cannot be combined with --repeat, --repeat-from, or --repeat-flag (use normal task update to modify the recurring rule)")
	}
	if strings.TrimSpace(opts.StartDate) == "" && strings.TrimSpace(opts.DueDate) == "" {
		return fmt.Errorf("--occurrence requires --start or --due to reschedule that occurrence")
	}
	return nil
}

func runTaskUpdateSingleOccurrence(opts taskUpdateOptions, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if err := validateSingleOccurrenceFlags(opts); err != nil {
		return failTyped("task update", "validation", err.Error(), "run: dida task --help", jsonOut, stdout, stderr)
	}
	if opts.TimeZone != "" {
		if _, err := loadValidatedLocation(opts.TimeZone); err != nil {
			return failTyped("task update", "validation", fmt.Sprintf("--timezone: %v", err), "run: dida task --help", jsonOut, stdout, stderr)
		}
	}

	// Pin the Web API client once for both the sync read and the subsequent atomic
	// write so concurrent cookie changes cannot mix tasks from account A into a write
	// authenticated as account B.
	cookieTok, err := auth.LoadCookieToken()
	if err != nil || strings.TrimSpace(cookieTok.Token) == "" {
		return failTyped("task update", "auth", "missing cookie auth; run: dida auth cookie set --token-stdin --json", "run: dida auth cookie set --token-stdin --json", jsonOut, stdout, stderr)
	}
	webClient := webapi.NewClient(cookieTok.Token)

	// Read the current recurring series task from Web API sync so we:
	// 1. Verify the task exists, belongs to --project, is active, and is recurring;
	// 2. Validate that --occurrence matches a real, non-excluded occurrence;
	// 3. Preserve all existing fields on the series task (Web /batch/task update
	//    overwrites omitted date/repeat fields).
	syncCtx, syncCancel := context.WithTimeout(context.Background(), 30*time.Second)
	syncPayload, err := webClient.FullSync(syncCtx)
	syncCancel()
	if err != nil {
		return failTyped("task update", "auth", err.Error(), "run: dida auth cookie set --token-stdin --json", jsonOut, stdout, stderr)
	}
	view := model.BuildSyncView(syncPayload.InboxID, syncPayload.Projects, syncPayload.Tasks, syncPayload.ProjectGroups, syncPayload.Tags, syncPayload.Filters, time.Now())

	resolveProject := func(id string) string {
		if strings.EqualFold(strings.TrimSpace(id), "inbox") && view.InboxID != "" {
			return view.InboxID
		}
		return id
	}
	requestedProjectID := resolveProject(opts.ProjectID)
	task, ok := model.FindTask(view.Tasks, opts.TaskID)
	if !ok {
		return failTyped("task update", "not_found", fmt.Sprintf("task %q not found in active sync; refusing to fall back to whole-series update", opts.TaskID), "run: dida task list --filter all --json", jsonOut, stdout, stderr)
	}
	taskProjectID := resolveProject(task.ProjectID)
	if taskProjectID != "" && requestedProjectID != "" && taskProjectID != requestedProjectID {
		return failTyped("task update", "validation", fmt.Sprintf("task %q belongs to project %q, not %q", opts.TaskID, task.ProjectID, opts.ProjectID), "pass the matching --project <project-id>", jsonOut, stdout, stderr)
	}
	if task.Deleted != 0 || task.Status != 0 {
		return failTyped("task update", "validation", fmt.Sprintf("task %q is not an active uncompleted task (status=%d, deleted=%d)", opts.TaskID, task.Status, task.Deleted), "", jsonOut, stdout, stderr)
	}

	plan, err := buildSingleOccurrencePlan(task, opts)
	if err != nil {
		return failTyped("task update", "validation", err.Error(), "single-occurrence reschedule requires an active recurring task with a supported RRULE and an exact matching --occurrence", jsonOut, stdout, stderr)
	}

	if len(plan.RequestedReminder) == 0 {
		if opts.DryRun {
			return writeSingleOccurrencePreview(plan, opts.Yes, jsonOut, stdout)
		}
		writeCtx, writeCancel := context.WithTimeout(context.Background(), 30*time.Second)
		result, err := webClient.BatchTask(writeCtx, plan.BatchPayload)
		writeCancel()
		if err != nil {
			return failTyped("task update", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if idErr := extractBatchTaskErrors(result); len(idErr) > 0 {
			return failTyped("task update", "api", fmt.Sprintf("webapi batch/task reported item errors: %v", idErr), "", jsonOut, stdout, stderr)
		}
		invalidateSyncCache()
		data := map[string]any{
			"taskId":          plan.SeriesTaskID,
			"projectId":       plan.ProjectID,
			"exceptionTaskId": plan.ExceptionTaskID,
			"occurrence":      plan.OccurrenceStart,
			"exDateKey":       plan.ExDateKey,
			"seriesAction":    plan.SeriesAction,
			"writePlan":       "webapi-single-occurrence",
			"result":          result,
		}
		if plan.NextSeriesStart != "" {
			data["nextSeriesStart"] = plan.NextSeriesStart
		}
		meta := map[string]any{
			"writePlan":       "webapi-single-occurrence",
			"seriesAction":    plan.SeriesAction,
			"exceptionTaskId": plan.ExceptionTaskID,
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "task update", Meta: meta, Data: data})
		}
		fmt.Fprintf(stdout, "Task occurrence rescheduled: series=%s exception=%s (%s)\n", plan.SeriesTaskID, plan.ExceptionTaskID, plan.SeriesAction)
		return 0
	}

	// Coordinated reminders path for the detached exception instance:
	// Step 1: atomic Web /batch/task using the already-pinned webClient
	// Step 2: OpenAPI POST /open/v1/task/{exceptionTaskId} for reminders only after credential-bound identity match
	return executeSingleOccurrenceWithReminders(webClient, cookieTok.Token, plan, opts.DryRun, jsonOut, stdout, stderr)
}

func buildSingleOccurrencePlan(series model.Task, opts taskUpdateOptions) (singleOccurrencePlan, error) {
	if strings.TrimSpace(series.RepeatFlag) == "" {
		return singleOccurrencePlan{}, fmt.Errorf("task %q is not a recurring task (missing repeatFlag); refusing to fall back to whole-series update", series.ID)
	}
	// RepeatFrom == "2" is "repeat by completion date" (web client DVH(e) disables single-cycle edit).
	if strings.TrimSpace(series.RepeatFrom) == "2" {
		return singleOccurrencePlan{}, fmt.Errorf("task %q repeats from completion date (repeatFrom=2), which does not support single-occurrence rescheduling", series.ID)
	}
	if strings.TrimSpace(series.StartDate) == "" {
		return singleOccurrencePlan{}, fmt.Errorf("recurring task %q has no startDate; cannot locate occurrence", series.ID)
	}

	rule, err := model.ParseRecurrenceRule(series.RepeatFlag)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("cannot safely reschedule single occurrence for task %q: %w", series.ID, err)
	}

	seriesTZ := strings.TrimSpace(series.TimeZone)
	if seriesTZ == "" {
		seriesTZ = "Asia/Shanghai"
	}
	seriesLoc, err := loadValidatedLocation(seriesTZ)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("recurring task %q has invalid timeZone %q: %w", series.ID, seriesTZ, err)
	}

	seriesStart, ok := model.ParseDidaTime(series.StartDate)
	if !ok {
		return singleOccurrencePlan{}, fmt.Errorf("recurring task %q has unparseable startDate %q", series.ID, series.StartDate)
	}

	occWire, err := normalizeTaskTimeStrict(opts.Occurrence, seriesTZ)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("--occurrence: %w", err)
	}
	occTime, ok := model.ParseDidaTime(occWire)
	if !ok {
		return singleOccurrencePlan{}, fmt.Errorf("--occurrence: failed to parse normalized time %q", occWire)
	}

	match, err := rule.LocateOccurrence(seriesStart, series.ExDate, occTime, seriesLoc, series.AllDay)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("could not locate occurrence on recurring task %q: %w", series.ID, err)
	}

	// Determine effective timezone, all-day state, and normalized new start/due for the detached exception instance.
	targetTZ := seriesTZ
	if strings.TrimSpace(opts.TimeZone) != "" {
		targetTZ = strings.TrimSpace(opts.TimeZone)
	}
	targetLoc, err := loadValidatedLocation(targetTZ)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("--timezone: %w", err)
	}
	targetAllDay := series.AllDay
	if opts.AllDay != nil {
		targetAllDay = *opts.AllDay
	}

	newStartWire, err := normalizeTaskTimeStrict(opts.StartDate, targetTZ)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("--start: %w", err)
	}
	newDueWire, err := normalizeTaskTimeStrict(opts.DueDate, targetTZ)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("--due: %w", err)
	}
	reminders, err := normalizeReminders(opts.Reminders)
	if err != nil {
		return singleOccurrencePlan{}, fmt.Errorf("--reminder: %w", err)
	}

	// Compute original span: calendar days for all-day tasks (DST-safe midnight preservation),
	// exact duration for timed tasks.
	hasOrigDue := false
	var origDuration time.Duration
	var origDaySpan int
	if series.DueDate != "" {
		if seriesDue, ok := model.ParseDidaTime(series.DueDate); ok && !seriesDue.Before(seriesStart) {
			hasOrigDue = true
			origDuration = seriesDue.Sub(seriesStart)
			origDaySpan = localDayDiff(seriesStart.In(seriesLoc), seriesDue.In(seriesLoc))
		}
	}

	if newStartWire == "" && newDueWire != "" {
		dueT, _ := model.ParseDidaTime(newDueWire)
		if hasOrigDue {
			if targetAllDay {
				dueLocal := dueT.In(targetLoc)
				newStartWire = time.Date(dueLocal.Year(), dueLocal.Month(), dueLocal.Day()-origDaySpan, 0, 0, 0, 0, targetLoc).UTC().Format(didaWireTimeUTC)
			} else if origDuration > 0 {
				newStartWire = dueT.Add(-origDuration).UTC().Format(didaWireTimeUTC)
			} else {
				newStartWire = newDueWire
			}
		} else {
			newStartWire = newDueWire
		}
	} else if newStartWire != "" && newDueWire == "" {
		// Only synthesize dueDate when the original task had a dueDate; preserve absent dueDate otherwise.
		if hasOrigDue {
			startT, _ := model.ParseDidaTime(newStartWire)
			if targetAllDay {
				startLocal := startT.In(targetLoc)
				newDueWire = time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day()+origDaySpan, 0, 0, 0, 0, targetLoc).UTC().Format(didaWireTimeUTC)
			} else if origDuration > 0 {
				newDueWire = startT.Add(origDuration).UTC().Format(didaWireTimeUTC)
			} else {
				newDueWire = newStartWire
			}
		}
	}
	if newStartWire != "" && newDueWire != "" {
		sT, _ := model.ParseDidaTime(newStartWire)
		dT, _ := model.ParseDidaTime(newDueWire)
		if dT.Before(sT) {
			return singleOccurrencePlan{}, fmt.Errorf("--due (%s) cannot be earlier than --start (%s)", opts.DueDate, opts.StartDate)
		}
	}

	// Clone raw task map so all untouched fields (content, desc, priority, tags, items,
	// existing reminders in Web object shape, etc.) are preserved when updating the series.
	seriesUpdate := cloneRawTaskMap(series)
	seriesUpdate["id"] = series.ID
	seriesUpdate["projectId"] = series.ProjectID
	seriesUpdate["repeatFlag"] = rule.DecrementCount()
	// Normalize any legacy string-array reminders on the cloned series object into
	// Web API reminder objects so /batch/task never receives string-array reminders (HTTP 500).
	if rawRems, ok := seriesUpdate["reminders"].([]any); ok {
		seriesUpdate["reminders"] = normalizeWebReminderObjects(rawRems, false)
	}

	var seriesAction string
	var nextSeriesStartWire string
	if match.IsCurrentSeries {
		seriesAction = "advance_series_head"
		nextStartLocal := match.NextSeriesStart.In(seriesLoc)
		nextSeriesStartWire = nextStartLocal.UTC().Format(didaWireTimeUTC)
		seriesUpdate["startDate"] = nextSeriesStartWire
		if hasOrigDue {
			if series.AllDay {
				nextDueLocal := time.Date(nextStartLocal.Year(), nextStartLocal.Month(), nextStartLocal.Day()+origDaySpan, 0, 0, 0, 0, seriesLoc)
				seriesUpdate["dueDate"] = nextDueLocal.UTC().Format(didaWireTimeUTC)
			} else {
				seriesUpdate["dueDate"] = nextStartLocal.Add(origDuration).UTC().Format(didaWireTimeUTC)
			}
		}
		// Keep existing exDate list intact when advancing the series head.
		if series.ExDate != nil {
			seriesUpdate["exDate"] = append([]string(nil), series.ExDate...)
		}
	} else {
		seriesAction = "append_exdate"
		exDates := append([]string(nil), series.ExDate...)
		if !slices.Contains(exDates, match.ExDateKey) {
			exDates = append(exDates, match.ExDateKey)
		}
		seriesUpdate["exDate"] = exDates
	}

	// Build detached single-occurrence instance (add) linked via repeatTaskId.
	excID := webapi.NewTaskID()
	excAdd := cloneRawTaskMap(series)
	excAdd["id"] = excID
	excAdd["projectId"] = series.ProjectID
	excAdd["status"] = 0
	excAdd["startDate"] = newStartWire
	if newDueWire != "" {
		excAdd["dueDate"] = newDueWire
	} else {
		delete(excAdd, "dueDate")
	}
	excAdd["timeZone"] = targetTZ
	excAdd["repeatTaskId"] = series.ID
	excAdd["exDate"] = []string{}
	delete(excAdd, "repeatFlag")
	delete(excAdd, "repeatFrom")
	delete(excAdd, "repeatFirstDate")
	delete(excAdd, "repeat")
	// Never send string-array reminders or duplicate reminder IDs in Web /batch/task add.
	if len(reminders) > 0 {
		delete(excAdd, "reminders")
	} else if rawRems, ok := excAdd["reminders"].([]any); ok {
		excAdd["reminders"] = normalizeWebReminderObjects(rawRems, true)
	}

	// Apply optional per-occurrence field overrides supplied by the user.
	if opts.Title != "" {
		excAdd["title"] = opts.Title
	}
	if opts.Content != "" {
		excAdd["content"] = opts.Content
	}
	if opts.Desc != "" {
		excAdd["desc"] = opts.Desc
	}
	if opts.AllDay != nil {
		excAdd["isAllDay"] = *opts.AllDay
	}
	if opts.IsFloating != nil {
		excAdd["isFloating"] = *opts.IsFloating
	}
	if opts.Priority >= 0 {
		excAdd["priority"] = opts.Priority
	}
	if opts.ColumnID != "" {
		excAdd["columnId"] = opts.ColumnID
	}
	if len(opts.Tags) > 0 {
		excAdd["tags"] = append([]string(nil), opts.Tags...)
	}
	if len(opts.Items) > 0 {
		excAdd["items"] = opts.Items
	}

	batchPayload := map[string]any{
		"add":    []map[string]any{excAdd},
		"update": []map[string]any{seriesUpdate},
	}

	return singleOccurrencePlan{
		SeriesTaskID:      series.ID,
		ProjectID:         series.ProjectID,
		ExceptionTaskID:   excID,
		OccurrenceStart:   match.OccurrenceStart.Format(time.RFC3339),
		ExDateKey:         match.ExDateKey,
		SeriesAction:      seriesAction,
		NextSeriesStart:   nextSeriesStartWire,
		SeriesUpdate:      seriesUpdate,
		ExceptionAdd:      excAdd,
		BatchPayload:      batchPayload,
		RequestedReminder: reminders,
	}, nil
}

func localDayDiff(start, end time.Time) int {
	s := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	e := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, time.UTC)
	return int(e.Sub(s) / (24 * time.Hour))
}

func writeSingleOccurrencePreview(plan singleOccurrencePlan, yes bool, jsonOut bool, stdout io.Writer) int {
	preview := map[string]any{
		"writePlan":       "webapi-single-occurrence",
		"seriesTaskId":    plan.SeriesTaskID,
		"exceptionTaskId": plan.ExceptionTaskID,
		"occurrence":      plan.OccurrenceStart,
		"exDateKey":       plan.ExDateKey,
		"seriesAction":    plan.SeriesAction,
		"batchPayload":    plan.BatchPayload,
	}
	if plan.NextSeriesStart != "" {
		preview["nextSeriesStart"] = plan.NextSeriesStart
	}
	data := map[string]any{
		"dryRun":  true,
		"payload": preview,
		"hint":    "remove --dry-run to execute this single-occurrence reschedule",
	}
	meta := map[string]any{
		"dryRun":       true,
		"writePlan":    "webapi-single-occurrence",
		"seriesAction": plan.SeriesAction,
	}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "task update", Meta: meta, Data: data})
	}
	fmt.Fprintf(stdout, "task update dry run (single-occurrence, %s). Remove --dry-run to execute.\n", plan.SeriesAction)
	fmt.Fprintf(stdout, "  series: %s -> %s\n", plan.SeriesTaskID, plan.SeriesAction)
	fmt.Fprintf(stdout, "  exception: %s (repeatTaskId=%s)\n", plan.ExceptionTaskID, plan.SeriesTaskID)
	return writeJSON(stdout, preview)
}

func executeSingleOccurrenceWithReminders(webClient *webapi.Client, webToken string, plan singleOccurrencePlan, dryRun bool, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	openPayload := map[string]any{
		"id":        plan.ExceptionTaskID,
		"projectId": plan.ProjectID,
		"reminders": plan.RequestedReminder,
	}
	preview := map[string]any{
		"writePlan":       "web+openapi-single-occurrence-reminders",
		"seriesTaskId":    plan.SeriesTaskID,
		"exceptionTaskId": plan.ExceptionTaskID,
		"occurrence":      plan.OccurrenceStart,
		"exDateKey":       plan.ExDateKey,
		"seriesAction":    plan.SeriesAction,
		"steps": []map[string]any{
			{"channel": "webapi", "action": "POST /batch/task (update series + add exception)", "payload": plan.BatchPayload},
			{"channel": "openapi", "action": "POST /open/v1/task/{taskId}", "payload": openPayload, "note": "reminders on detached exception instance only; requires matching account identity"},
		},
	}
	if dryRun {
		if jsonOut {
			return writeJSON(stdout, envelope{
				OK:      true,
				Command: "task update",
				Meta:    map[string]any{"dryRun": true, "writePlan": "web+openapi-single-occurrence-reminders", "seriesAction": plan.SeriesAction},
				Data:    map[string]any{"dryRun": true, "hint": "remove --dry-run to execute this single-occurrence reschedule", "payload": preview},
			})
		}
		fmt.Fprintf(stdout, "Dry-run task update (single-occurrence + openapi reminders, %s)\n", plan.SeriesAction)
		fmt.Fprintf(stdout, "  1) webapi batch/task: update series %s + add exception %s\n", plan.SeriesTaskID, plan.ExceptionTaskID)
		fmt.Fprintf(stdout, "  2) openapi reminders on %s: %s\n", plan.ExceptionTaskID, strings.Join(plan.RequestedReminder, ", "))
		return 0
	}

	oaToken, _, oaTokErr := openapi.LoadAccessToken()
	if oaTokErr != nil || strings.TrimSpace(oaToken) == "" {
		return failTyped("task update", "auth",
			"reminders require OpenAPI auth (Web API string-array reminders return HTTP 500)",
			"set DIDA365_OPENAPI_TOKEN or run: dida openapi login --browser --json && dida account verify --json",
			jsonOut, stdout, stderr)
	}
	credFPs := map[string]string{
		identity.ChannelWebAPI:  identity.CredentialFingerprint(webToken),
		identity.ChannelOpenAPI: identity.CredentialFingerprint(oaToken),
	}
	if err := identity.GuardMultiChannelWriteWithCreds([]string{identity.ChannelWebAPI, identity.ChannelOpenAPI}, credFPs); err != nil {
		return failTyped("task update", "identity", err.Error(), "run: dida account verify --json", jsonOut, stdout, stderr)
	}
	oaClient := openapi.NewClient(oaToken)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	webResult, webErr := webClient.BatchTask(ctx, plan.BatchPayload)
	if webErr != nil {
		return failTyped("task update", "api", webErr.Error(), "", jsonOut, stdout, stderr)
	}
	if idErr := extractBatchTaskErrors(webResult); len(idErr) > 0 {
		return failTyped("task update", "api", fmt.Sprintf("webapi batch/task reported item errors: %v", idErr), "", jsonOut, stdout, stderr)
	}
	invalidateSyncCache()

	oaResult, oaErr := oaClient.UpdateTask(ctx, plan.ExceptionTaskID, openPayload)

	data := map[string]any{
		"taskId":          plan.SeriesTaskID,
		"projectId":       plan.ProjectID,
		"exceptionTaskId": plan.ExceptionTaskID,
		"occurrence":      plan.OccurrenceStart,
		"exDateKey":       plan.ExDateKey,
		"seriesAction":    plan.SeriesAction,
		"writePlan":       "web+openapi-single-occurrence-reminders",
		"result":          webResult,
		"openapiResult":   oaResult,
	}
	if plan.NextSeriesStart != "" {
		data["nextSeriesStart"] = plan.NextSeriesStart
	}
	meta := map[string]any{
		"writePlan":       "web+openapi-single-occurrence-reminders",
		"seriesAction":    plan.SeriesAction,
		"exceptionTaskId": plan.ExceptionTaskID,
		"reminders":       plan.RequestedReminder,
	}
	if oaErr != nil {
		data["warnings"] = []string{"openapi reminders failed: " + oaErr.Error()}
		if jsonOut {
			_ = writeJSON(stdout, envelope{
				OK:      false,
				Command: "task update",
				Meta:    meta,
				Data:    data,
				Error: &cliError{
					Type:    "api",
					Message: "single-occurrence web write succeeded but openapi reminders failed: " + oaErr.Error(),
					Hint:    "exception task exists; re-run account verify and openapi task update for reminders",
				},
			})
			return 1
		}
		fmt.Fprintf(stderr, "dida: single-occurrence web write succeeded (exception=%s) but openapi reminders failed: %v\n", plan.ExceptionTaskID, oaErr)
		return 1
	}
	data["remindersApplied"] = plan.RequestedReminder
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "task update", Meta: meta, Data: data})
	}
	fmt.Fprintf(stdout, "Task occurrence rescheduled: series=%s exception=%s (reminders via openapi)\n", plan.SeriesTaskID, plan.ExceptionTaskID)
	return 0
}

func cloneRawTaskMap(task model.Task) map[string]any {
	out := map[string]any{}
	if rawMap, ok := task.Raw.(map[string]any); ok {
		// Deep copy via JSON roundtrip using standard library to avoid sharing slices/maps.
		if encoded, err := json.Marshal(rawMap); err == nil {
			_ = json.Unmarshal(encoded, &out)
		}
	}
	if len(out) == 0 {
		// Fallback when model.Task was constructed without Raw (e.g. unit tests).
		out["id"] = task.ID
		out["projectId"] = task.ProjectID
		out["title"] = task.Title
		if task.Content != "" {
			out["content"] = task.Content
		}
		if task.Desc != "" {
			out["desc"] = task.Desc
		}
		out["isAllDay"] = task.AllDay
		if task.StartDate != "" {
			out["startDate"] = task.StartDate
		}
		if task.DueDate != "" {
			out["dueDate"] = task.DueDate
		}
		if task.TimeZone != "" {
			out["timeZone"] = task.TimeZone
		}
		if task.RepeatFlag != "" {
			out["repeatFlag"] = task.RepeatFlag
		}
		if task.RepeatFrom != "" {
			out["repeatFrom"] = task.RepeatFrom
		}
		if task.Priority != 0 {
			out["priority"] = task.Priority
		}
		if task.ColumnID != "" {
			out["columnId"] = task.ColumnID
		}
		if len(task.Tags) > 0 {
			out["tags"] = append([]string(nil), task.Tags...)
		}
		if len(task.Items) > 0 {
			out["items"] = task.Items
		}
		out["isFloating"] = task.IsFloating
		out["status"] = task.Status
	}
	for _, k := range serverManagedTaskKeys {
		delete(out, k)
	}
	return out
}

// normalizeWebReminderObjects converts mixed reminder entries (Web objects
// {id, trigger} or legacy TRIGGER strings) into valid Web API reminder objects.
// When regenerateIDs is true (for a newly detached exception task), every entry
// receives a fresh ID so it never collides with the parent series' reminders.
func normalizeWebReminderObjects(raw []any, regenerateIDs bool) []any {
	if len(raw) == 0 {
		return []any{}
	}
	out := make([]any, 0, len(raw))
	for _, item := range raw {
		switch typed := item.(type) {
		case map[string]any:
			copied := make(map[string]any, len(typed))
			for k, v := range typed {
				copied[k] = v
			}
			idStr, _ := copied["id"].(string)
			if regenerateIDs || strings.TrimSpace(idStr) == "" {
				copied["id"] = webapi.NewTaskID()
			}
			out = append(out, copied)
		case string:
			trig := strings.TrimSpace(typed)
			if trig == "" {
				continue
			}
			out = append(out, map[string]any{
				"id":      webapi.NewTaskID(),
				"trigger": trig,
			})
		}
	}
	return out
}

func extractBatchTaskErrors(result map[string]any) map[string]any {
	if result == nil {
		return nil
	}
	id2err, ok := result["id2error"].(map[string]any)
	if !ok || len(id2err) == 0 {
		return nil
	}
	return id2err
}
