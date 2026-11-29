package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/auth"
	"github.com/DeliciousBuding/dida-cli/internal/identity"
	"github.com/DeliciousBuding/dida-cli/internal/openapi"
	"github.com/DeliciousBuding/dida-cli/internal/webapi"
)

// applyTaskFieldNormalization normalizes --start/--due/--reminder after flag parse.
// When preserveEmptyTZ is true (used by task update), an omitted --timezone stays
// empty in the returned timezone string while zoneless dates still parse in Asia/Shanghai.
func applyTaskFieldNormalization(start, due, tz string, reminders []string, preserveEmptyTZ bool) (string, string, string, []string, error) {
	explicitTZ := strings.TrimSpace(tz)
	parseTZ := explicitTZ
	if parseTZ == "" {
		parseTZ = "Asia/Shanghai"
	} else {
		if _, err := loadValidatedLocation(explicitTZ); err != nil {
			return "", "", "", nil, fmt.Errorf("--timezone: %w", err)
		}
	}
	var err error
	if start, err = normalizeTaskTimeStrict(start, parseTZ); err != nil {
		return "", "", "", nil, fmt.Errorf("--start: %w", err)
	}
	if due, err = normalizeTaskTimeStrict(due, parseTZ); err != nil {
		return "", "", "", nil, fmt.Errorf("--due: %w", err)
	}
	reminders, err = normalizeReminders(reminders)
	if err != nil {
		return "", "", "", nil, fmt.Errorf("--reminder: %w", err)
	}
	outTZ := parseTZ
	if preserveEmptyTZ && explicitTZ == "" {
		outTZ = ""
	}
	return start, due, outTZ, reminders, nil
}

type coordClientError struct {
	errType string
	message string
	hint    string
}

// resolveCoordinatedClients loads and pins both Web API and OpenAPI clients in a
// single step and verifies that both active credentials match the fingerprints
// recorded by `dida account verify`. Pinning the loaded Web client prevents TOCTOU
// cookie rotation between identity verification and the subsequent write.
func resolveCoordinatedClients() (*webapi.Client, *openapi.Client, *coordClientError) {
	cookieTok, cookieErr := auth.LoadCookieToken()
	if cookieErr != nil || strings.TrimSpace(cookieTok.Token) == "" {
		return nil, nil, &coordClientError{
			errType: "auth",
			message: "missing cookie auth; run: dida auth cookie set --token-stdin --json",
			hint:    "run: dida auth cookie set --token-stdin --json",
		}
	}
	oaToken, _, err := openapi.LoadAccessToken()
	if err != nil || strings.TrimSpace(oaToken) == "" {
		return nil, nil, &coordClientError{
			errType: "auth",
			message: "reminders require OpenAPI auth (Web API string-array reminders return HTTP 500)",
			hint:    "set DIDA365_OPENAPI_TOKEN or run: dida openapi login --browser --json && dida account verify --json",
		}
	}
	credFPs := map[string]string{
		identity.ChannelWebAPI:  identity.CredentialFingerprint(cookieTok.Token),
		identity.ChannelOpenAPI: identity.CredentialFingerprint(oaToken),
	}
	if err := identity.GuardMultiChannelWriteWithCreds([]string{identity.ChannelWebAPI, identity.ChannelOpenAPI}, credFPs); err != nil {
		return nil, nil, &coordClientError{
			errType: "identity",
			message: err.Error(),
			hint:    "run: dida account verify --json",
		}
	}
	return webapi.NewClient(cookieTok.Token), openapi.NewClient(oaToken), nil
}

func writeTaskWithOptionalReminders(
	command string,
	task webapi.TaskMutation,
	isCreate bool,
	dryRun bool,
	yes bool,
	jsonOut bool,
	stdout io.Writer,
	stderr io.Writer,
) int {
	reminders := append([]string(nil), task.Reminders...)
	task.Reminders = nil // never send reminders on Web batch/task (known HTTP 500)

	if len(reminders) == 0 {
		payload := map[string]any{}
		if isCreate {
			payload["add"] = []webapi.TaskMutation{task}
		} else {
			payload["update"] = []webapi.TaskMutation{task}
		}
		if dryRun {
			return writeMutationPreview(command, payload, yes, jsonOut, stdout, stderr)
		}
		var result map[string]any
		var err error
		if isCreate {
			result, err = executeMutation(func(ctx context.Context, client *webapi.Client) (map[string]any, error) {
				return client.CreateTask(ctx, task)
			})
		} else {
			result, err = executeMutation(func(ctx context.Context, client *webapi.Client) (map[string]any, error) {
				return client.UpdateTask(ctx, task)
			})
		}
		if err != nil {
			return failTyped(command, "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		data := map[string]any{"taskId": task.ID, "projectId": task.ProjectID, "result": result, "writePlan": "webapi"}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: command, Meta: map[string]any{"writePlan": "webapi"}, Data: data})
		}
		fmt.Fprintf(stdout, "%s: %s\n", commandLabel(command), task.ID)
		return 0
	}

	webPayload := map[string]any{}
	if isCreate {
		webPayload["add"] = []webapi.TaskMutation{task}
	} else {
		webPayload["update"] = []webapi.TaskMutation{task}
	}
	openPayload := map[string]any{
		"id":        task.ID,
		"projectId": task.ProjectID,
		"reminders": reminders,
	}
	action := "POST /batch/task update"
	if isCreate {
		action = "POST /batch/task add"
	}
	preview := map[string]any{
		"writePlan": "web+openapi-reminders",
		"steps": []map[string]any{
			{"channel": "webapi", "action": action, "payload": webPayload},
			{"channel": "openapi", "action": "POST /open/v1/task/{taskId}", "payload": openPayload, "note": "reminders only; requires matching account identity"},
		},
		"hint": "Web API rejects task reminders (HTTP 500); OpenAPI applies reminders after identity match",
	}
	// Dry-run previews the two-step plan without network or identity gate.
	if dryRun {
		if jsonOut {
			return writeJSON(stdout, envelope{
				OK:      true,
				Command: command,
				Meta:    map[string]any{"dryRun": true, "writePlan": "web+openapi-reminders"},
				Data: map[string]any{
					"dryRun":  true,
					"hint":    "remove --dry-run to execute this write",
					"payload": preview,
				},
			})
		}
		fmt.Fprintf(stdout, "Dry-run %s (web+openapi-reminders)\n", command)
		fmt.Fprintf(stdout, "  1) webapi task body without reminders\n")
		fmt.Fprintf(stdout, "  2) openapi reminders: %s\n", strings.Join(reminders, ", "))
		return 0
	}

	// Execute path: load & pin both channel clients with credential-bound identity guard.
	webClient, oaClient, coordErr := resolveCoordinatedClients()
	if coordErr != nil {
		return failTyped(command, coordErr.errType, coordErr.message, coordErr.hint, jsonOut, stdout, stderr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var webResult map[string]any
	var err error
	if isCreate {
		webResult, err = webClient.CreateTask(ctx, task)
	} else {
		webResult, err = webClient.UpdateTask(ctx, task)
	}
	if err != nil {
		return failTyped(command, "api", err.Error(), "", jsonOut, stdout, stderr)
	}
	if idErr := extractBatchTaskErrors(webResult); len(idErr) > 0 {
		return failTyped(command, "api", fmt.Sprintf("webapi batch/task reported item errors: %v", idErr), "", jsonOut, stdout, stderr)
	}
	invalidateSyncCache()

	oaResult, oaErr := oaClient.UpdateTask(ctx, task.ID, openPayload)

	userID := ""
	var match *bool
	if store, loadErr := identity.Load(); loadErr == nil {
		if web, ok := store.Get(identity.ChannelWebAPI); ok {
			userID = web.UserID
		}
		res := identity.EvaluateMatch(store)
		match = res.Match
	}

	data := map[string]any{
		"taskId":        task.ID,
		"projectId":     task.ProjectID,
		"result":        webResult,
		"writePlan":     "web+openapi-reminders",
		"openapiResult": oaResult,
	}
	if userID != "" {
		data["accountUserId"] = userID
	}
	meta := map[string]any{
		"writePlan":     "web+openapi-reminders",
		"accountUserId": userID,
		"identityMatch": match,
		"reminders":     reminders,
	}
	if oaErr != nil {
		data["warnings"] = []string{"openapi reminders failed: " + oaErr.Error()}
		if jsonOut {
			_ = writeJSON(stdout, envelope{
				OK:      false,
				Command: command,
				Meta:    meta,
				Data:    data,
				Error: &cliError{
					Type:    "api",
					Message: "web task write succeeded but openapi reminders failed: " + oaErr.Error(),
					Hint:    "task exists; re-run account verify and openapi task update for reminders",
				},
			})
			return 1
		}
		fmt.Fprintf(stderr, "dida: web task write succeeded but openapi reminders failed: %v\n", oaErr)
		fmt.Fprintf(stderr, "task id: %s\n", task.ID)
		return 1
	}
	data["remindersApplied"] = reminders
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: command, Meta: meta, Data: data})
	}
	fmt.Fprintf(stdout, "%s: %s (reminders via openapi)\n", commandLabel(command), task.ID)
	return 0
}

func commandLabel(command string) string {
	switch command {
	case "task create":
		return "Task created"
	case "task update":
		return "Task updated"
	default:
		return command
	}
}

// verifyAccountIdentities hits live APIs in parallel and rewrites identity.json.
func verifyAccountIdentities(ctx context.Context) (map[string]any, error) {
	store, err := identity.Load()
	if err != nil {
		store = &identity.Store{Channels: map[string]identity.ChannelIdentity{}}
	}

	cookieTok, cookieErr := auth.LoadCookieToken()
	hasCookie := cookieErr == nil
	accessToken, _, openErr := openapi.LoadAccessToken()
	hasOpenAPI := openErr == nil && strings.TrimSpace(accessToken) != ""

	var (
		wg           sync.WaitGroup
		webStatus    map[string]any
		webStatusErr error
		webProfile   map[string]any
		webSync      *webapi.SyncPayload
		webSyncErr   error
		openProjects []map[string]any
		openProjErr  error
	)

	if hasCookie {
		webClient := webapi.NewClient(cookieTok.Token)
		wg.Add(3)
		go func() {
			defer wg.Done()
			webStatus, webStatusErr = webClient.UserStatus(ctx)
		}()
		go func() {
			defer wg.Done()
			webProfile, _ = webClient.UserProfile(ctx)
		}()
		go func() {
			defer wg.Done()
			webSync, webSyncErr = webClient.FullSync(ctx)
		}()
	}

	if hasOpenAPI {
		openClient := openapi.NewClient(accessToken)
		wg.Add(1)
		go func() {
			defer wg.Done()
			openProjects, openProjErr = openClient.Projects(ctx)
		}()
	}

	wg.Wait()

	if hasCookie {
		if webStatusErr != nil {
			return nil, fmt.Errorf("webapi user status: %w", webStatusErr)
		}
		projectFP := ""
		if webSyncErr == nil && webSync != nil {
			projectFP = identity.ProjectFingerprint(identity.ExtractProjectIDs(webSync.Projects))
		} else if existing, ok := store.Get(identity.ChannelWebAPI); ok && existing.CredFP == identity.CredentialFingerprint(cookieTok.Token) {
			projectFP = existing.ProjectFP
		}
		store.Put(identity.ChannelIdentity{
			Channel:    identity.ChannelWebAPI,
			UserID:     identity.StringField(webStatus, "userId"),
			Name:       identity.StringField(webProfile, "displayName", "name"),
			ProjectFP:  projectFP,
			CredFP:     identity.CredentialFingerprint(cookieTok.Token),
			VerifiedAt: time.Now().UnixMilli(),
			Source:     "account-verify",
		})
	}

	if hasOpenAPI {
		if openProjErr != nil {
			return nil, fmt.Errorf("openapi project list: %w", openProjErr)
		}
		fp := identity.ProjectFingerprint(identity.ExtractProjectIDs(openProjects))
		userID, name := "", ""
		if web, ok := store.Get(identity.ChannelWebAPI); ok && web.ProjectFP != "" && web.ProjectFP == fp {
			userID, name = web.UserID, web.Name
		}
		store.Put(identity.ChannelIdentity{
			Channel:    identity.ChannelOpenAPI,
			UserID:     userID,
			Name:       name,
			ProjectFP:  fp,
			CredFP:     identity.CredentialFingerprint(accessToken),
			VerifiedAt: time.Now().UnixMilli(),
			Source:     "account-verify",
		})
	}

	if err := store.Save(); err != nil {
		return nil, err
	}
	match := identity.EvaluateMatch(store)
	return map[string]any{
		"identities":          store.Channels,
		"identity_match":      match.Match,
		"match_reason":        match.Reason,
		"identity_path":       identity.Path(),
		"allow_cross_account": strings.TrimSpace(os.Getenv("DIDA_ALLOW_CROSS_ACCOUNT")) == "1",
	}, nil
}

func accountWhoami() map[string]any {
	store, err := identity.Load()
	if err != nil {
		store = &identity.Store{Channels: map[string]identity.ChannelIdentity{}}
	}
	match := identity.EvaluateMatch(store)
	return map[string]any{
		"identities":          store.Channels,
		"identity_match":      match.Match,
		"match_reason":        match.Reason,
		"identity_path":       identity.Path(),
		"allow_cross_account": strings.TrimSpace(os.Getenv("DIDA_ALLOW_CROSS_ACCOUNT")) == "1",
		"note":                "cached identity only; run dida account verify --json to refresh from live APIs",
	}
}
