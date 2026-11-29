package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/openapi"
)

const (
	defaultOpenAPICallbackHost = "127.0.0.1"
	defaultOpenAPICallbackPort = 17890
)

var openBrowser = openBrowserURL
var revokeOpenAPIToken = openapi.RevokeToken

func runOpenAPI(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printOpenAPIHelp(stdout)
		return 0
	}
	switch args[0] {
	case "doctor":
		return runOpenAPIDoctor(jsonOut, stdout, stderr)
	case "status":
		return runOpenAPIStatus(jsonOut, stdout, stderr)
	case "logout":
		return runOpenAPILogout(jsonOut, stdout, stderr)
	case "client":
		return runOpenAPIClient(args[1:], jsonOut, stdout, stderr)
	case "login":
		return runOpenAPILogin(args[1:], jsonOut, stdout, stderr)
	case "auth-url":
		return runOpenAPIAuthURL(args[1:], jsonOut, stdout, stderr)
	case "exchange-code":
		return runOpenAPIExchangeCode(args[1:], jsonOut, stdout, stderr)
	case "listen-callback":
		return runOpenAPIListenCallback(args[1:], jsonOut, stdout, stderr)
	case "call":
		return runOpenAPICall(args[1:], jsonOut, stdout, stderr)
	case "project":
		return runOpenAPIProject(args[1:], jsonOut, stdout, stderr)
	case "task":
		return runOpenAPITask(args[1:], jsonOut, stdout, stderr)
	case "focus":
		return runOpenAPIFocus(args[1:], jsonOut, stdout, stderr)
	case "habit":
		return runOpenAPIHabit(args[1:], jsonOut, stdout, stderr)
	default:
		return fail("openapi", fmt.Sprintf("unknown openapi command %q", args[0]), jsonOut, stdout, stderr)
	}
}

type openAPICallOptions struct {
	Method     string
	Path       string
	Payload    any
	HasPayload bool
	DryRun     bool
	Yes        bool
}

func runOpenAPICall(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args) {
		printOpenAPIHelp(stdout)
		return 0
	}
	options, err := parseOpenAPICallFlags(args)
	if err != nil {
		return failTyped("openapi call", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if options.DryRun {
		data := map[string]any{
			"dry_run": true,
			"method":  options.Method,
			"path":    options.Path,
		}
		if options.HasPayload {
			data["payload"] = options.Payload
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi call", Data: data})
	}
	if !isOpenAPIReadOnlyRequest(options.Method, options.Path) && !options.Yes {
		return failTyped("openapi call", "confirmation_required", "non-read OpenAPI call requires --yes", "preview with --dry-run first", jsonOut, stdout, stderr)
	}
	accessToken, _, err := openapi.LoadAccessToken()
	if err != nil {
		return failTyped("openapi call", "auth", err.Error(), "set DIDA365_OPENAPI_TOKEN or run dida openapi login", jsonOut, stdout, stderr)
	}
	client := openapi.NewClient(accessToken)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var body io.Reader
	if options.HasPayload {
		encoded, err := json.Marshal(options.Payload)
		if err != nil {
			return failTyped("openapi call", "validation", fmt.Sprintf("encode request payload: %v", err), "", jsonOut, stdout, stderr)
		}
		body = bytes.NewReader(encoded)
	}
	var result any
	if err := client.Do(ctx, options.Method, options.Path, body, &result); err != nil {
		return failTyped("openapi call", "api", err.Error(), "", jsonOut, stdout, stderr)
	}
	return writeJSON(stdout, envelope{OK: true, Command: "openapi call", Data: map[string]any{"method": options.Method, "path": options.Path, "result": result}})
}

func parseOpenAPICallFlags(args []string) (openAPICallOptions, error) {
	if len(args) < 2 {
		return openAPICallOptions{}, fmt.Errorf("usage: dida openapi call <GET|POST|PUT|DELETE> <path> [--args-json <json>|--args-file <file>] [--dry-run|--yes]")
	}
	method := strings.ToUpper(strings.TrimSpace(args[0]))
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		return openAPICallOptions{}, fmt.Errorf("method must be one of GET, POST, PUT, or DELETE")
	}
	path := strings.TrimSpace(args[1])
	if !strings.HasPrefix(path, "/") {
		return openAPICallOptions{}, fmt.Errorf("path must start with /")
	}
	parsed, err := url.Parse(path)
	if err != nil || parsed.IsAbs() || parsed.Host != "" {
		return openAPICallOptions{}, fmt.Errorf("path must be relative to the OpenAPI base URL")
	}
	if strings.Contains(parsed.Path, "..") {
		return openAPICallOptions{}, fmt.Errorf("path must not contain parent traversal")
	}
	options := openAPICallOptions{Method: method, Path: path}
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "--args-json":
			if i+1 >= len(args) {
				return openAPICallOptions{}, fmt.Errorf("--args-json requires a value")
			}
			if err := json.Unmarshal([]byte(args[i+1]), &options.Payload); err != nil {
				return openAPICallOptions{}, fmt.Errorf("decode --args-json: %w", err)
			}
			options.HasPayload = true
			i++
		case "--args-file":
			if i+1 >= len(args) {
				return openAPICallOptions{}, fmt.Errorf("--args-file requires a path")
			}
			data, err := os.ReadFile(args[i+1])
			if err != nil {
				return openAPICallOptions{}, fmt.Errorf("read args file: %w", err)
			}
			if err := json.Unmarshal(data, &options.Payload); err != nil {
				return openAPICallOptions{}, fmt.Errorf("decode args file: %w", err)
			}
			options.HasPayload = true
			i++
		case "--dry-run":
			options.DryRun = true
		case "--yes":
			options.Yes = true
		default:
			return openAPICallOptions{}, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if options.DryRun && options.Yes {
		return openAPICallOptions{}, fmt.Errorf("--dry-run and --yes are mutually exclusive")
	}
	if method == http.MethodGet && options.HasPayload {
		return openAPICallOptions{}, fmt.Errorf("GET requests must not include a JSON payload")
	}
	return options, nil
}

func isOpenAPIReadOnlyRequest(method string, path string) bool {
	if method == http.MethodGet {
		return true
	}
	if method != http.MethodPost {
		return false
	}
	basePath := strings.SplitN(path, "?", 2)[0]
	switch basePath {
	case "/preference", "/task/completed", "/task/filter", "/task/search", "/task/undone":
		return true
	default:
		return false
	}
}

func runOpenAPIClient(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args) {
		printOpenAPIClientHelp(stdout)
		return 0
	}
	switch args[0] {
	case "status":
		data := map[string]any{"client": openapi.ClientConfigStatus()}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi client status", Data: data})
		}
		fmt.Fprintf(stdout, "OpenAPI client config available: %v\n", data["client"].(map[string]any)["available"])
		return 0
	case "set":
		clientID, clientSecret, err := parseOpenAPIClientSetFlags(args[1:])
		if err != nil {
			return failTyped("openapi client set", "validation", err.Error(), "run: dida openapi client --help", jsonOut, stdout, stderr)
		}
		cfg, err := openapi.SaveClientConfig(clientID, clientSecret)
		if err != nil {
			return failTyped("openapi client set", "auth", err.Error(), "", jsonOut, stdout, stderr)
		}
		data := map[string]any{
			"saved":                   true,
			"client_id_preview":       openapi.RedactForStatus(cfg.ClientID),
			"client_secret_available": true,
			"next":                    "dida openapi doctor --json",
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi client set", Data: data})
		}
		fmt.Fprintln(stdout, "OpenAPI client config saved.")
		fmt.Fprintln(stdout, "Next: dida openapi doctor --json")
		return 0
	case "clear":
		if err := openapi.ClearClientConfig(); err != nil {
			return failTyped("openapi client clear", "auth", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi client clear", Data: map[string]any{"client_config_cleared": true}})
		}
		fmt.Fprintln(stdout, "OpenAPI client config cleared.")
		return 0
	default:
		return fail("openapi client", fmt.Sprintf("unknown client subcommand %q", args[0]), jsonOut, stdout, stderr)
	}
}

func parseOpenAPIClientSetFlags(args []string) (string, string, error) {
	clientID := ""
	secretFromStdin := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--id", "--client-id":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--id requires a value")
			}
			clientID = strings.TrimSpace(args[i+1])
			i++
		case "--secret-stdin":
			secretFromStdin = true
		default:
			return "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if clientID == "" {
		return "", "", fmt.Errorf("missing required --id")
	}
	if !secretFromStdin {
		return "", "", fmt.Errorf("missing required --secret-stdin")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, maxTokenStdinBytes+1))
	if err != nil {
		return "", "", fmt.Errorf("read client secret from stdin: %w", err)
	}
	if int64(len(data)) > maxTokenStdinBytes {
		return "", "", fmt.Errorf("client secret stdin exceeded %d bytes", maxTokenStdinBytes)
	}
	clientSecret := strings.TrimSpace(string(data))
	if clientSecret == "" {
		return "", "", fmt.Errorf("empty openapi client secret")
	}
	return clientID, clientSecret, nil
}

func runOpenAPIDoctor(jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	clientID, err := openapi.ResolveClientID("")
	clientSecret, err2 := openapi.ResolveClientSecret("")
	tokenStatus := openapi.TokenStatus()
	clientIDAvailable := err == nil && clientID != ""
	clientSecretAvailable := err2 == nil && clientSecret != ""
	tokenAvailable := tokenStatus["available"] == true
	data := map[string]any{
		"client_id_available":     clientIDAvailable,
		"client_secret_available": clientSecretAvailable,
		"client_config":           openapi.ClientConfigStatus(),
		"token":                   tokenStatus,
		"base_url":                openapi.DefaultAPIBaseURL,
		"auth_url":                openapi.DefaultAuthBaseURL + "/oauth/authorize",
		"default_redirect_uri":    defaultOpenAPIRedirectURI(),
		"default_scope":           openapi.DefaultScopes,
		"next":                    openAPIDoctorNextActions(clientIDAvailable, clientSecretAvailable, tokenAvailable),
	}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "openapi doctor", Data: data})
	}
	fmt.Fprintf(stdout, "OpenAPI client id: %v\n", data["client_id_available"])
	fmt.Fprintf(stdout, "OpenAPI client secret: %v\n", data["client_secret_available"])
	fmt.Fprintf(stdout, "OpenAPI token: %v\n", tokenStatus["available"])
	fmt.Fprintf(stdout, "OpenAPI token source: %v\n", tokenStatus["source"])
	fmt.Fprintf(stdout, "Default redirect URI: %s\n", data["default_redirect_uri"])
	return 0
}

func openAPIDoctorNextActions(clientIDAvailable bool, clientSecretAvailable bool, tokenAvailable bool) []string {
	actions := []string{}
	if !tokenAvailable {
		actions = append(actions, "set DIDA365_OPENAPI_TOKEN for single-account use")
		if !clientIDAvailable || !clientSecretAvailable {
			actions = append(actions, "or run dida openapi client set --id <client-id> --secret-stdin --json")
		}
		actions = append(actions, "configure the developer app OAuth redirect URL as "+defaultOpenAPIRedirectURI())
		actions = append(actions, "dida openapi login --browser --json")
	}
	if tokenAvailable {
		actions = append(actions, "dida openapi project list --json")
	}
	return actions
}

func runOpenAPIStatus(jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	data := map[string]any{"token": openapi.TokenStatus()}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "openapi status", Data: data})
	}
	fmt.Fprintf(stdout, "OpenAPI token available: %v\n", data["token"].(map[string]any)["available"])
	fmt.Fprintf(stdout, "OpenAPI token source: %v\n", data["token"].(map[string]any)["source"])
	return 0
}

func runOpenAPILogout(jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	tokenStatus := openapi.TokenStatus()
	revokeAttempted := false
	revokeSucceeded := false
	revokeError := ""
	if tokenStatus["source"] == "oauth" {
		revokeAttempted = true
		token, err := openapi.LoadToken()
		if err != nil {
			revokeError = "saved token could not be read"
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err = revokeOpenAPIToken(ctx, token.AccessToken)
			cancel()
			if err != nil {
				revokeError = err.Error()
			} else {
				revokeSucceeded = true
			}
		}
	}
	if err := openapi.ClearToken(); err != nil {
		return failTyped("openapi logout", "auth", err.Error(), "", jsonOut, stdout, stderr)
	}
	tokenStatus = openapi.TokenStatus()
	remoteRevoke := map[string]any{
		"attempted": revokeAttempted,
		"revoked":   revokeSucceeded,
	}
	if revokeError != "" {
		remoteRevoke["error"] = revokeError
	}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "openapi logout", Data: map[string]any{
			"token_cleared": true,
			"remote_revoke": remoteRevoke,
			"token_status":  tokenStatus,
		}})
	}
	fmt.Fprintln(stdout, "Saved OpenAPI OAuth token cleared.")
	if revokeAttempted {
		if revokeSucceeded {
			fmt.Fprintln(stdout, "Remote OAuth token revocation succeeded.")
		} else {
			fmt.Fprintf(stdout, "Remote OAuth token revocation failed: %s\n", revokeError)
		}
	}
	if tokenStatus["source"] == "env" {
		fmt.Fprintln(stdout, "DIDA365_OPENAPI_TOKEN remains active for this process.")
	}
	return 0
}

func runOpenAPILogin(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	redirectURI, scope, state, host, port, timeout, noOpen, err := parseOpenAPILoginFlags(args)
	if err != nil {
		return failTyped("openapi login", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if jsonOut && noOpen {
		return failTyped("openapi login", "validation", "--no-open cannot be combined with --json login", "use `dida openapi auth-url --json` and `dida openapi listen-callback --json` for manual OAuth flows", jsonOut, stdout, stderr)
	}
	clientID, err := openapi.ResolveClientID("")
	if err != nil {
		return failTyped("openapi login", "auth", err.Error(), "set DIDA365_OPENAPI_CLIENT_ID", jsonOut, stdout, stderr)
	}
	clientSecret, err := openapi.ResolveClientSecret("")
	if err != nil {
		return failTyped("openapi login", "auth", err.Error(), "set DIDA365_OPENAPI_CLIENT_SECRET", jsonOut, stdout, stderr)
	}
	redirectURI, host, port, err = normalizeOpenAPICallback(redirectURI, host, port)
	if err != nil {
		return failTyped("openapi login", "validation", err.Error(), "use a local redirect URI like http://127.0.0.1:17890/callback", jsonOut, stdout, stderr)
	}
	authURL := openapi.AuthorizationURL(clientID, redirectURI, scope, state)
	type callbackResult struct {
		code  string
		state string
	}
	codeCh := make(chan callbackResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		select {
		case codeCh <- callbackResult{code: r.URL.Query().Get("code"), state: r.URL.Query().Get("state")}:
		default:
		}
		writeOpenAPICallbackPage(w, "Authorization received", "DidaCLI received the OpenAPI callback. Return to the terminal to finish token exchange.")
	})
	addr := fmt.Sprintf("%s:%d", host, port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return failTyped("openapi login", "callback", fmt.Sprintf("listen on %s: %v", addr, err), "choose another port with --port or update the developer app redirect URI", jsonOut, stdout, stderr)
	}
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	if !noOpen {
		if err := openBrowser(authURL); err != nil {
			_ = server.Close()
			details := map[string]any{
				"authorization_url": authURL,
				"redirect_uri":      redirectURI,
				"listen_address":    addr,
				"next": []string{
					"open authorization_url manually in a local browser",
					"confirm the developer app redirect URL exactly matches " + redirectURI,
					"or run `dida openapi auth-url --json` and `dida openapi listen-callback --json` as a manual two-step flow",
				},
			}
			return failTypedDetails("openapi login", "browser", fmt.Sprintf("open local browser: %v", err), "open error.details.authorization_url manually or use the manual OAuth commands in error.details.next", details, jsonOut, stdout, stderr)
		}
	}
	if !jsonOut {
		fmt.Fprintf(stdout, "Listening for OAuth callback on %s\n", addr)
		if noOpen {
			fmt.Fprintln(stdout, "Open this URL in a browser and finish authorization:")
		} else {
			fmt.Fprintln(stdout, "Browser launch was requested. If no window appears, open this URL manually:")
		}
		fmt.Fprintln(stdout, authURL)
		fmt.Fprintln(stdout, "After authorization, keep this terminal open until the callback is received.")
	}
	select {
	case result := <-codeCh:
		_ = server.Close()
		if err := validateOpenAPICallback(state, result.code, result.state); err != nil {
			return failTyped("openapi login", "auth", err.Error(), "", jsonOut, stdout, stderr)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		token, err := openapi.ExchangeCode(ctx, clientID, clientSecret, result.code, redirectURI, scope)
		if err != nil {
			return failTyped("openapi login", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if err := openapi.SaveToken(token); err != nil {
			return failTyped("openapi login", "auth", err.Error(), "", jsonOut, stdout, stderr)
		}
		data := map[string]any{"saved": true, "authorization_url": authURL, "redirect_uri": redirectURI, "state": result.state, "scope": scope, "token": openapi.TokenStatus()}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi login", Data: data})
		}
		fmt.Fprintln(stdout, "OpenAPI token saved.")
		return 0
	case <-time.After(timeout):
		_ = server.Close()
		details := map[string]any{
			"authorization_url": authURL,
			"redirect_uri":      redirectURI,
			"scope":             scope,
			"state":             state,
			"listen_address":    addr,
			"next": []string{
				"confirm the developer app redirect URL exactly matches " + redirectURI,
				"open authorization_url in a local browser that can reach the callback listener",
				"or run `dida openapi auth-url --json` and `dida openapi listen-callback --json` as a manual two-step flow",
			},
		}
		return failTypedDetails("openapi login", "timeout", "timed out waiting for OAuth callback", "complete browser authorization or use the manual OAuth commands in error.details.next", details, jsonOut, stdout, stderr)
	}
}

func newOAuthState() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "dida-" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("dida-%d", time.Now().UnixNano())
}

func validateOpenAPICallback(expectedState string, code string, gotState string) error {
	if code == "" {
		return fmt.Errorf("oauth callback did not include code")
	}
	if strings.TrimSpace(expectedState) == "" {
		return fmt.Errorf("oauth expected state must not be empty")
	}
	if gotState != expectedState {
		return fmt.Errorf("oauth callback state mismatch")
	}
	return nil
}

func normalizeOpenAPICallback(redirectURI string, host string, port int) (string, string, int, error) {
	if strings.TrimSpace(redirectURI) == "" {
		if !isLoopbackHost(host) {
			return "", "", 0, fmt.Errorf("--host must be localhost or a loopback IP")
		}
		if port <= 0 || port > 65535 {
			return "", "", 0, fmt.Errorf("--port must be between 1 and 65535")
		}
		return fmt.Sprintf("http://%s:%d/callback", host, port), host, port, nil
	}
	parsed, err := url.Parse(redirectURI)
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid --redirect-uri: %w", err)
	}
	if parsed.Scheme != "http" {
		return "", "", 0, fmt.Errorf("--redirect-uri must use http for the local callback listener")
	}
	if parsed.Path != "/callback" {
		return "", "", 0, fmt.Errorf("--redirect-uri path must be /callback")
	}
	hostname := parsed.Hostname()
	if hostname == "" {
		return "", "", 0, fmt.Errorf("--redirect-uri must include a host")
	}
	if !isLoopbackHost(hostname) {
		return "", "", 0, fmt.Errorf("--redirect-uri host must be localhost or a loopback IP")
	}
	portValue := 80
	if parsed.Port() != "" {
		parsedPort, err := parseIntStrict(parsed.Port())
		if err != nil || parsedPort <= 0 || parsedPort > 65535 {
			return "", "", 0, fmt.Errorf("--redirect-uri port must be between 1 and 65535")
		}
		portValue = parsedPort
	}
	return redirectURI, hostname, portValue, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func runOpenAPIAuthURL(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	redirectURI, scope, state, err := parseOpenAPIAuthURLFlags(args)
	if err != nil {
		return failTyped("openapi auth-url", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	clientID, err := openapi.ResolveClientID("")
	if err != nil {
		return failTyped("openapi auth-url", "auth", err.Error(), "set DIDA365_OPENAPI_CLIENT_ID", jsonOut, stdout, stderr)
	}
	url := openapi.AuthorizationURL(clientID, redirectURI, scope, state)
	data := map[string]any{"authorization_url": url, "redirect_uri": redirectURI, "scope": scope, "state": state}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "openapi auth-url", Data: data})
	}
	fmt.Fprintln(stdout, url)
	return 0
}

func runOpenAPIExchangeCode(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	code, redirectURI, scope, err := parseOpenAPIExchangeFlags(args)
	if err != nil {
		return failTyped("openapi exchange-code", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	clientID, err := openapi.ResolveClientID("")
	if err != nil {
		return failTyped("openapi exchange-code", "auth", err.Error(), "set DIDA365_OPENAPI_CLIENT_ID", jsonOut, stdout, stderr)
	}
	clientSecret, err := openapi.ResolveClientSecret("")
	if err != nil {
		return failTyped("openapi exchange-code", "auth", err.Error(), "set DIDA365_OPENAPI_CLIENT_SECRET", jsonOut, stdout, stderr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	token, err := openapi.ExchangeCode(ctx, clientID, clientSecret, code, redirectURI, scope)
	if err != nil {
		return failTyped("openapi exchange-code", "api", err.Error(), "", jsonOut, stdout, stderr)
	}
	if err := openapi.SaveToken(token); err != nil {
		return failTyped("openapi exchange-code", "auth", err.Error(), "", jsonOut, stdout, stderr)
	}
	data := map[string]any{"saved": true, "token": openapi.TokenStatus()}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "openapi exchange-code", Data: data})
	}
	fmt.Fprintln(stdout, "OpenAPI token saved.")
	return 0
}

func runOpenAPIListenCallback(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	host, port, err := parseOpenAPIListenFlags(args)
	if err != nil {
		return failTyped("openapi listen-callback", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if !isLoopbackHost(host) {
		return failTyped("openapi listen-callback", "validation", fmt.Sprintf("--host %q is not a loopback address; use 127.0.0.1 or localhost to avoid exposing the OAuth callback to the network", host), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	redirectURI := fmt.Sprintf("http://%s:%d/callback", host, port)
	codeCh := make(chan map[string]string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		values := map[string]string{
			"code":  r.URL.Query().Get("code"),
			"state": r.URL.Query().Get("state"),
		}
		select {
		case codeCh <- values:
		default:
		}
		writeOpenAPICallbackPage(w, "Callback received", "The OAuth callback reached DidaCLI. Return to the terminal window to continue.")
	})
	listener, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		return failTyped("openapi listen-callback", "network", fmt.Sprintf("listen callback on %s:%d: %v", host, port, err), "choose a free port with --port", jsonOut, stdout, stderr)
	}
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	select {
	case values := <-codeCh:
		_ = server.Close()
		data := map[string]any{"redirect_uri": redirectURI, "code": values["code"], "state": values["state"]}
		if jsonOut {
			_ = writeJSON(stdout, envelope{OK: true, Command: "openapi listen-callback", Data: data})
			return 0
		}
		fmt.Fprintf(stdout, "Code: %s\nState: %s\n", values["code"], values["state"])
		return 0
	case <-time.After(10 * time.Minute):
		_ = server.Close()
		return failTyped("openapi listen-callback", "timeout", "timed out waiting for OAuth callback", "", jsonOut, stdout, stderr)
	}
}

func runOpenAPIProject(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args) {
		printOpenAPIHelp(stdout)
		return 0
	}
	if err := validateOpenAPIProjectArgs(args); err != nil {
		return failTyped("openapi project "+args[0], "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if handled, code := runOpenAPIProjectDryRun(args, jsonOut, stdout, stderr); handled {
		return code
	}
	accessToken, _, err := openapi.LoadAccessToken()
	if err != nil {
		return failTyped("openapi project "+args[0], "auth", err.Error(), "set DIDA365_OPENAPI_TOKEN or run dida openapi login", jsonOut, stdout, stderr)
	}
	client := openapi.NewClient(accessToken)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch args[0] {
	case "list":
		projects, err := client.Projects(ctx)
		if err != nil {
			return failTyped("openapi project list", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		meta := map[string]any{"count": len(projects)}
		data := map[string]any{"projects": projects}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi project list", Meta: meta, Data: data})
		}
		printMapList(stdout, projects, "openapi projects")
		return 0
	case "get":
		if len(args) != 2 {
			return failTyped("openapi project get", "validation", "usage: dida openapi project get <project-id>", "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		project, err := client.Project(ctx, args[1])
		if err != nil {
			return failTyped("openapi project get", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi project get", Data: map[string]any{"project": project}})
		}
		return writeJSON(stdout, project)
	case "data":
		if len(args) != 2 {
			return failTyped("openapi project data", "validation", "usage: dida openapi project data <project-id>", "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		data, err := client.ProjectData(ctx, args[1])
		if err != nil {
			return failTyped("openapi project data", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi project data", Data: data})
		}
		return writeJSON(stdout, data)
	case "create":
		payload, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		if err != nil {
			return failTyped("openapi project create", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		project, err := client.CreateProject(ctx, payload)
		if err != nil {
			return failTyped("openapi project create", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi project create", Data: map[string]any{"project": project}})
		}
		return writeJSON(stdout, project)
	case "update":
		projectID, payload, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "project")
		if err != nil {
			return failTyped("openapi project update", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		project, err := client.UpdateProject(ctx, projectID, payload)
		if err != nil {
			return failTyped("openapi project update", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi project update", Data: map[string]any{"project": project}})
		}
		return writeJSON(stdout, project)
	case "delete":
		projectID, _, yes, err := parseOpenAPIProjectDeleteFlags(args[1:])
		if err != nil {
			return failTyped("openapi project delete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		if !yes {
			return failTyped("openapi project delete", "confirmation_required", "openapi project delete requires --yes", "preview with --dry-run first", jsonOut, stdout, stderr)
		}
		if err := client.DeleteProject(ctx, projectID); err != nil {
			return failTyped("openapi project delete", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi project delete", Data: map[string]any{"project_id": projectID}})
	default:
		return failTyped("openapi project", "validation", fmt.Sprintf("unknown openapi project command %q", args[0]), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
}

func validateOpenAPIProjectArgs(args []string) error {
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return fmt.Errorf("usage: dida openapi project list")
		}
	case "get":
		if len(args) != 2 {
			return fmt.Errorf("usage: dida openapi project get <project-id>")
		}
		return validateIDArg("project", args[1])
	case "data":
		if len(args) != 2 {
			return fmt.Errorf("usage: dida openapi project data <project-id>")
		}
		return validateIDArg("project", args[1])
	case "create":
		_, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		return err
	case "update":
		_, _, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "project")
		return err
	case "delete":
		_, _, _, err := parseOpenAPIProjectDeleteFlags(args[1:])
		return err
	default:
		return fmt.Errorf("unknown project subcommand %q", args[0])
	}
	return nil
}

func runOpenAPITask(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args) {
		printOpenAPIHelp(stdout)
		return 0
	}
	if err := validateOpenAPITaskArgs(args); err != nil {
		if args[0] == "delete" && err.Error() == "openapi task delete requires --yes" {
			return failTyped("openapi task delete", "confirmation_required", err.Error(), "preview with --dry-run first", jsonOut, stdout, stderr)
		}
		return failTyped("openapi task "+args[0], "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if handled, code := runOpenAPITaskDryRun(args, jsonOut, stdout, stderr); handled {
		return code
	}
	accessToken, _, err := openapi.LoadAccessToken()
	if err != nil {
		return failTyped("openapi task "+args[0], "auth", err.Error(), "set DIDA365_OPENAPI_TOKEN or run dida openapi login", jsonOut, stdout, stderr)
	}
	client := openapi.NewClient(accessToken)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch args[0] {
	case "get":
		projectID, taskID, err := parseOpenAPITaskTargetFlags(args[1:])
		if err != nil {
			return failTyped("openapi task get", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		task, err := client.Task(ctx, projectID, taskID)
		if err != nil {
			return failTyped("openapi task get", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi task get", Data: map[string]any{"task": task}})
		}
		return writeJSON(stdout, task)
	case "create":
		payload, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		if err != nil {
			return failTyped("openapi task create", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		task, err := client.CreateTask(ctx, payload)
		if err != nil {
			return failTyped("openapi task create", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi task create", Data: map[string]any{"task": task}})
		}
		return writeJSON(stdout, task)
	case "update":
		taskID, payload, _, err := parseOpenAPITaskUpdateFlags(args[1:])
		if err != nil {
			return failTyped("openapi task update", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		if _, ok := payload["id"]; !ok {
			payload["id"] = taskID
		}
		task, err := client.UpdateTask(ctx, taskID, payload)
		if err != nil {
			return failTyped("openapi task update", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "openapi task update", Data: map[string]any{"task": task}})
		}
		return writeJSON(stdout, task)
	case "complete":
		projectID, taskID, _, err := parseOpenAPITaskTargetWriteFlags(args[1:], false)
		if err != nil {
			return failTyped("openapi task complete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		if err := client.CompleteTask(ctx, projectID, taskID); err != nil {
			return failTyped("openapi task complete", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi task complete", Data: map[string]any{"project_id": projectID, "task_id": taskID}})
	case "delete":
		projectID, taskID, _, err := parseOpenAPITaskTargetWriteFlags(args[1:], true)
		if err != nil {
			return failTyped("openapi task delete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		if err := client.DeleteTask(ctx, projectID, taskID); err != nil {
			return failTyped("openapi task delete", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi task delete", Data: map[string]any{"project_id": projectID, "task_id": taskID}})
	case "move":
		payload, _, err := parseOpenAPIAnyJSONWriteFlags(args[1:])
		if err != nil {
			return failTyped("openapi task move", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		result, err := client.MoveTasks(ctx, payload)
		if err != nil {
			return failTyped("openapi task move", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi task move", Data: map[string]any{"result": result}})
	case "completed":
		payload, err := parseOpenAPIJSONReadFlags(args[1:])
		if err != nil {
			return failTyped("openapi task completed", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		tasks, err := client.CompletedTasks(ctx, payload)
		if err != nil {
			return failTyped("openapi task completed", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi task completed", Meta: map[string]any{"count": len(tasks)}, Data: map[string]any{"tasks": tasks}})
	case "filter":
		payload, err := parseOpenAPIJSONReadFlags(args[1:])
		if err != nil {
			return failTyped("openapi task filter", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		tasks, err := client.FilterTasks(ctx, payload)
		if err != nil {
			return failTyped("openapi task filter", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi task filter", Meta: map[string]any{"count": len(tasks)}, Data: map[string]any{"tasks": tasks}})
	default:
		return failTyped("openapi task", "validation", fmt.Sprintf("unknown openapi task command %q", args[0]), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
}

func validateOpenAPITaskArgs(args []string) error {
	switch args[0] {
	case "get":
		_, _, err := parseOpenAPITaskTargetFlags(args[1:])
		return err
	case "create":
		_, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		return err
	case "update":
		_, _, _, err := parseOpenAPITaskUpdateFlags(args[1:])
		return err
	case "complete":
		_, _, _, err := parseOpenAPITaskTargetWriteFlags(args[1:], false)
		return err
	case "delete":
		_, _, _, err := parseOpenAPITaskTargetWriteFlags(args[1:], true)
		return err
	case "move":
		_, _, err := parseOpenAPIAnyJSONWriteFlags(args[1:])
		return err
	case "completed", "filter":
		_, err := parseOpenAPIJSONReadFlags(args[1:])
		return err
	default:
		return fmt.Errorf("unknown openapi task command %q", args[0])
	}
}

func runOpenAPIFocus(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args) {
		printOpenAPIHelp(stdout)
		return 0
	}
	if err := validateOpenAPIFocusArgs(args); err != nil {
		return failTyped("openapi focus "+args[0], "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if args[0] == "delete" && openAPIHasFlag(args[1:], "--dry-run") {
		focusID, focusType, _, _, err := parseOpenAPIFocusDeleteFlags(args[1:])
		if err != nil {
			return failTyped("openapi focus delete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi focus delete", Data: map[string]any{"dry_run": true, "focus_id": focusID, "type": focusType}})
	}
	accessToken, _, err := openapi.LoadAccessToken()
	if err != nil {
		return failTyped("openapi focus "+args[0], "auth", err.Error(), "set DIDA365_OPENAPI_TOKEN or run dida openapi login", jsonOut, stdout, stderr)
	}
	client := openapi.NewClient(accessToken)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch args[0] {
	case "get":
		focusID, focusType, err := parseOpenAPIFocusGetFlags(args[1:])
		if err != nil {
			return failTyped("openapi focus get", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		focus, err := client.Focus(ctx, focusID, focusType)
		if err != nil {
			return failTyped("openapi focus get", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi focus get", Data: map[string]any{"focus": focus}})
	case "list":
		from, to, focusType, err := parseOpenAPIFocusListFlags(args[1:])
		if err != nil {
			return failTyped("openapi focus list", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		focuses, err := client.Focuses(ctx, from, to, focusType)
		if err != nil {
			return failTyped("openapi focus list", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi focus list", Meta: map[string]any{"count": len(focuses)}, Data: map[string]any{"focuses": focuses}})
	case "delete":
		focusID, focusType, _, yes, err := parseOpenAPIFocusDeleteFlags(args[1:])
		if err != nil {
			return failTyped("openapi focus delete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		if !yes {
			return failTyped("openapi focus delete", "confirmation_required", "openapi focus delete requires --yes", "preview first with --dry-run", jsonOut, stdout, stderr)
		}
		result, err := client.DeleteFocus(ctx, focusID, focusType)
		if err != nil {
			return failTyped("openapi focus delete", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi focus delete", Data: map[string]any{"result": result}})
	default:
		return failTyped("openapi focus", "validation", fmt.Sprintf("unknown openapi focus command %q", args[0]), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
}

func validateOpenAPIFocusArgs(args []string) error {
	switch args[0] {
	case "get":
		_, _, err := parseOpenAPIFocusGetFlags(args[1:])
		return err
	case "list":
		_, _, _, err := parseOpenAPIFocusListFlags(args[1:])
		return err
	case "delete":
		_, _, _, _, err := parseOpenAPIFocusDeleteFlags(args[1:])
		return err
	default:
		return fmt.Errorf("unknown openapi focus command %q", args[0])
	}
}

func runOpenAPIHabit(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || hasHelpFlag(args) {
		printOpenAPIHelp(stdout)
		return 0
	}
	if err := validateOpenAPIHabitArgs(args); err != nil {
		return failTyped("openapi habit "+args[0], "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
	if handled, code := runOpenAPIHabitDryRun(args, jsonOut, stdout, stderr); handled {
		return code
	}
	accessToken, _, err := openapi.LoadAccessToken()
	if err != nil {
		return failTyped("openapi habit "+args[0], "auth", err.Error(), "set DIDA365_OPENAPI_TOKEN or run dida openapi login", jsonOut, stdout, stderr)
	}
	client := openapi.NewClient(accessToken)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch args[0] {
	case "list":
		habits, err := client.Habits(ctx)
		if err != nil {
			return failTyped("openapi habit list", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi habit list", Meta: map[string]any{"count": len(habits)}, Data: map[string]any{"habits": habits}})
	case "get":
		habitID, err := parseOpenAPISingleID(args[1:], "habit")
		if err != nil {
			return failTyped("openapi habit get", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		habit, err := client.Habit(ctx, habitID)
		if err != nil {
			return failTyped("openapi habit get", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi habit get", Data: map[string]any{"habit": habit}})
	case "create":
		payload, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		if err != nil {
			return failTyped("openapi habit create", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		habit, err := client.CreateHabit(ctx, payload)
		if err != nil {
			return failTyped("openapi habit create", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi habit create", Data: map[string]any{"habit": habit}})
	case "update":
		habitID, payload, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "habit")
		if err != nil {
			return failTyped("openapi habit update", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		habit, err := client.UpdateHabit(ctx, habitID, payload)
		if err != nil {
			return failTyped("openapi habit update", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi habit update", Data: map[string]any{"habit": habit}})
	case "checkin":
		habitID, payload, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "habit")
		if err != nil {
			return failTyped("openapi habit checkin", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		checkin, err := client.UpsertHabitCheckin(ctx, habitID, payload)
		if err != nil {
			return failTyped("openapi habit checkin", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi habit checkin", Data: map[string]any{"checkin": checkin}})
	case "checkins":
		habitIDs, from, to, err := parseOpenAPIHabitCheckinsFlags(args[1:])
		if err != nil {
			return failTyped("openapi habit checkins", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		checkins, err := client.HabitCheckins(ctx, habitIDs, from, to)
		if err != nil {
			return failTyped("openapi habit checkins", "api", err.Error(), "", jsonOut, stdout, stderr)
		}
		return writeJSON(stdout, envelope{OK: true, Command: "openapi habit checkins", Meta: map[string]any{"count": len(checkins)}, Data: map[string]any{"checkins": checkins}})
	default:
		return failTyped("openapi habit", "validation", fmt.Sprintf("unknown openapi habit command %q", args[0]), "run: dida openapi --help", jsonOut, stdout, stderr)
	}
}

func validateOpenAPIHabitArgs(args []string) error {
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return fmt.Errorf("usage: dida openapi habit list")
		}
	case "get":
		_, err := parseOpenAPISingleID(args[1:], "habit")
		return err
	case "create":
		_, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		return err
	case "update", "checkin":
		_, _, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "habit")
		return err
	case "checkins":
		_, _, _, err := parseOpenAPIHabitCheckinsFlags(args[1:])
		return err
	default:
		return fmt.Errorf("unknown openapi habit command %q", args[0])
	}
	return nil
}

func runOpenAPITaskDryRun(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) (bool, int) {
	if !openAPIHasFlag(args[1:], "--dry-run") {
		return false, 0
	}
	switch args[0] {
	case "create":
		payload, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		if err != nil {
			return true, failTyped("openapi task create", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi task create", Data: map[string]any{"dry_run": true, "payload": payload}})
	case "update":
		taskID, payload, _, err := parseOpenAPITaskUpdateFlags(args[1:])
		if err != nil {
			return true, failTyped("openapi task update", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		if _, ok := payload["id"]; !ok {
			payload["id"] = taskID
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi task update", Data: map[string]any{"dry_run": true, "task_id": taskID, "payload": payload}})
	case "complete":
		projectID, taskID, _, err := parseOpenAPITaskTargetWriteFlags(args[1:], false)
		if err != nil {
			return true, failTyped("openapi task complete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi task complete", Data: map[string]any{"dry_run": true, "project_id": projectID, "task_id": taskID}})
	case "delete":
		projectID, taskID, _, err := parseOpenAPITaskTargetWriteFlags(args[1:], true)
		if err != nil {
			return true, failTyped("openapi task delete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi task delete", Data: map[string]any{"dry_run": true, "project_id": projectID, "task_id": taskID}})
	case "move":
		payload, _, err := parseOpenAPIAnyJSONWriteFlags(args[1:])
		if err != nil {
			return true, failTyped("openapi task move", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi task move", Data: map[string]any{"dry_run": true, "payload": payload}})
	default:
		return false, 0
	}
}

func runOpenAPIProjectDryRun(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) (bool, int) {
	if !openAPIHasFlag(args[1:], "--dry-run") {
		return false, 0
	}
	switch args[0] {
	case "create":
		payload, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		if err != nil {
			return true, failTyped("openapi project create", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi project create", Data: map[string]any{"dry_run": true, "payload": payload}})
	case "update":
		projectID, payload, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "project")
		if err != nil {
			return true, failTyped("openapi project update", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi project update", Data: map[string]any{"dry_run": true, "project_id": projectID, "payload": payload}})
	case "delete":
		projectID, _, _, err := parseOpenAPIProjectDeleteFlags(args[1:])
		if err != nil {
			return true, failTyped("openapi project delete", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi project delete", Data: map[string]any{"dry_run": true, "project_id": projectID}})
	default:
		return false, 0
	}
}

func runOpenAPIHabitDryRun(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) (bool, int) {
	if !openAPIHasFlag(args[1:], "--dry-run") {
		return false, 0
	}
	switch args[0] {
	case "create":
		payload, _, err := parseOpenAPIJSONWriteFlags(args[1:])
		if err != nil {
			return true, failTyped("openapi habit create", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi habit create", Data: map[string]any{"dry_run": true, "payload": payload}})
	case "update":
		habitID, payload, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "habit")
		if err != nil {
			return true, failTyped("openapi habit update", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi habit update", Data: map[string]any{"dry_run": true, "habit_id": habitID, "payload": payload}})
	case "checkin":
		habitID, payload, _, err := parseOpenAPIIDJSONWriteFlags(args[1:], "habit")
		if err != nil {
			return true, failTyped("openapi habit checkin", "validation", err.Error(), "run: dida openapi --help", jsonOut, stdout, stderr)
		}
		return true, writeJSON(stdout, envelope{OK: true, Command: "openapi habit checkin", Data: map[string]any{"dry_run": true, "habit_id": habitID, "payload": payload}})
	default:
		return false, 0
	}
}

func parseOpenAPIProjectDeleteFlags(args []string) (string, bool, bool, error) {
	projectID := ""
	dryRun := false
	yes := false
	for _, arg := range args {
		switch arg {
		case "--dry-run":
			dryRun = true
		case "--yes":
			yes = true
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false, false, fmt.Errorf("unknown flag %q", arg)
			}
			if projectID != "" {
				return "", false, false, fmt.Errorf("unexpected argument %q", arg)
			}
			projectID = arg
		}
	}
	if projectID == "" {
		return "", false, false, fmt.Errorf("usage: dida openapi project delete <project-id> [--dry-run|--yes]")
	}
	return projectID, dryRun, yes, nil
}

func parseOpenAPIAuthURLFlags(args []string) (string, string, string, error) {
	redirectURI := defaultOpenAPIRedirectURI()
	scope := openapi.DefaultScopes
	state := newOAuthState()
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--redirect-uri":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--redirect-uri requires a value")
			}
			redirectURI = args[i+1]
			i++
		case "--scope":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--scope requires a value")
			}
			scope = args[i+1]
			i++
		case "--state":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--state requires a value")
			}
			state = args[i+1]
			i++
		default:
			return "", "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	return redirectURI, scope, state, nil
}

func parseOpenAPITaskTargetFlags(args []string) (string, string, error) {
	projectID := ""
	taskID := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--project requires a value")
			}
			parsedProjectID, err := parseIDValue(args, i+1, "project")
			if err != nil {
				return "", "", err
			}
			projectID = parsedProjectID
			i++
		case "--task":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--task requires a value")
			}
			parsedTaskID, err := parseIDValue(args, i+1, "task")
			if err != nil {
				return "", "", err
			}
			taskID = parsedTaskID
			i++
		default:
			return "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if projectID == "" {
		return "", "", fmt.Errorf("missing required --project")
	}
	if taskID == "" {
		return "", "", fmt.Errorf("missing required --task")
	}
	return projectID, taskID, nil
}

func parseOpenAPITaskTargetWriteFlags(args []string, requireYes bool) (string, string, bool, error) {
	projectID := ""
	taskID := ""
	dryRun := false
	yes := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project":
			if i+1 >= len(args) {
				return "", "", false, fmt.Errorf("--project requires a value")
			}
			parsedProjectID, err := parseIDValue(args, i+1, "project")
			if err != nil {
				return "", "", false, err
			}
			projectID = parsedProjectID
			i++
		case "--task":
			if i+1 >= len(args) {
				return "", "", false, fmt.Errorf("--task requires a value")
			}
			parsedTaskID, err := parseIDValue(args, i+1, "task")
			if err != nil {
				return "", "", false, err
			}
			taskID = parsedTaskID
			i++
		case "--dry-run":
			dryRun = true
		case "--yes":
			yes = true
		default:
			return "", "", false, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if projectID == "" {
		return "", "", false, fmt.Errorf("missing required --project")
	}
	if taskID == "" {
		return "", "", false, fmt.Errorf("missing required --task")
	}
	if requireYes && !dryRun && !yes {
		return "", "", false, fmt.Errorf("openapi task delete requires --yes")
	}
	return projectID, taskID, dryRun, nil
}

func parseOpenAPITaskUpdateFlags(args []string) (string, map[string]any, bool, error) {
	if len(args) == 0 {
		return "", nil, false, fmt.Errorf("usage: dida openapi task update <task-id> --args-json <json> [--dry-run]")
	}
	taskID := args[0]
	if err := validateIDArg("task", taskID); err != nil {
		return "", nil, false, err
	}
	payload, dryRun, err := parseOpenAPIJSONWriteFlags(args[1:])
	return taskID, payload, dryRun, err
}

func parseOpenAPIFocusGetFlags(args []string) (string, string, error) {
	if len(args) == 0 {
		return "", "", fmt.Errorf("usage: dida openapi focus get <focus-id> --type 0|1")
	}
	focusID := args[0]
	if err := validateIDArg("focus", focusID); err != nil {
		return "", "", err
	}
	focusType := "0"
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--type":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--type requires 0 or 1")
			}
			focusType = args[i+1]
			i++
		default:
			return "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if focusType != "0" && focusType != "1" {
		return "", "", fmt.Errorf("--type must be 0 or 1")
	}
	return focusID, focusType, nil
}

func parseOpenAPIFocusListFlags(args []string) (string, string, string, error) {
	from := ""
	to := ""
	focusType := "0"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--from":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--from requires a value")
			}
			from = args[i+1]
			i++
		case "--to":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--to requires a value")
			}
			to = args[i+1]
			i++
		case "--type":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--type requires 0 or 1")
			}
			focusType = args[i+1]
			i++
		default:
			return "", "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if from == "" {
		return "", "", "", fmt.Errorf("missing required --from")
	}
	if to == "" {
		return "", "", "", fmt.Errorf("missing required --to")
	}
	if focusType != "0" && focusType != "1" {
		return "", "", "", fmt.Errorf("--type must be 0 or 1")
	}
	return from, to, focusType, nil
}

func parseOpenAPIFocusDeleteFlags(args []string) (string, string, bool, bool, error) {
	focusID, focusType, err := parseOpenAPIFocusGetFlags(argsWithoutBooleans(args, "--dry-run", "--yes"))
	if err != nil {
		return "", "", false, false, err
	}
	return focusID, focusType, openAPIHasFlag(args, "--dry-run"), openAPIHasFlag(args, "--yes"), nil
}

func parseOpenAPISingleID(args []string, name string) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("usage: dida openapi %s get <%s-id>", name, name)
	}
	if err := validateIDArg(name, args[0]); err != nil {
		return "", err
	}
	return args[0], nil
}

func parseOpenAPIIDJSONWriteFlags(args []string, name string) (string, map[string]any, bool, error) {
	if len(args) == 0 {
		return "", nil, false, fmt.Errorf("usage: dida openapi %s <command> <%s-id> --args-json <json> [--dry-run]", name, name)
	}
	id := args[0]
	if err := validateIDArg(name, id); err != nil {
		return "", nil, false, err
	}
	payload, dryRun, err := parseOpenAPIJSONWriteFlags(args[1:])
	return id, payload, dryRun, err
}

func parseOpenAPIHabitCheckinsFlags(args []string) (string, string, string, error) {
	habitIDs := ""
	from := ""
	to := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--habit-ids", "--habits":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("%s requires a comma-separated value", args[i])
			}
			habitIDs = args[i+1]
			i++
		case "--from":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--from requires YYYYMMDD")
			}
			from = args[i+1]
			i++
		case "--to":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--to requires YYYYMMDD")
			}
			to = args[i+1]
			i++
		default:
			return "", "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if habitIDs == "" {
		return "", "", "", fmt.Errorf("missing required --habit-ids")
	}
	if from == "" {
		return "", "", "", fmt.Errorf("missing required --from")
	}
	if to == "" {
		return "", "", "", fmt.Errorf("missing required --to")
	}
	return habitIDs, from, to, nil
}

func argsWithoutBooleans(args []string, names ...string) []string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if containsString(names, arg) {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func containsString(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func openAPIHasFlag(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag {
			return true
		}
	}
	return false
}

func parseOpenAPIJSONReadFlags(args []string) (map[string]any, error) {
	payload, _, err := parseOpenAPIJSONWriteFlags(args)
	return payload, err
}

func parseOpenAPIJSONWriteFlags(args []string) (map[string]any, bool, error) {
	raw, dryRun, err := parseOpenAPIAnyJSONWriteFlags(args)
	if err != nil {
		return nil, false, err
	}
	payload, ok := raw.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("--args-json must decode to a JSON object")
	}
	return payload, dryRun, nil
}

func parseOpenAPIAnyJSONWriteFlags(args []string) (any, bool, error) {
	var payload any = map[string]any{}
	dryRun := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--args-json":
			if i+1 >= len(args) {
				return nil, false, fmt.Errorf("--args-json requires a value")
			}
			if err := decodeJSONArg(args[i+1], &payload); err != nil {
				return nil, false, err
			}
			i++
		case "--dry-run":
			dryRun = true
		default:
			return nil, false, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	return payload, dryRun, nil
}

func decodeJSONArg(value string, out any) error {
	if err := json.Unmarshal([]byte(value), out); err != nil {
		return fmt.Errorf("decode --args-json: %w", err)
	}
	return nil
}

func parseOpenAPIExchangeFlags(args []string) (string, string, string, error) {
	code := ""
	redirectURI := defaultOpenAPIRedirectURI()
	scope := openapi.DefaultScopes
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--code":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--code requires a value")
			}
			code = args[i+1]
			i++
		case "--redirect-uri":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--redirect-uri requires a value")
			}
			redirectURI = args[i+1]
			i++
		case "--scope":
			if i+1 >= len(args) {
				return "", "", "", fmt.Errorf("--scope requires a value")
			}
			scope = args[i+1]
			i++
		default:
			return "", "", "", fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if code == "" {
		return "", "", "", fmt.Errorf("missing --code")
	}
	return code, redirectURI, scope, nil
}

func parseOpenAPIListenFlags(args []string) (string, int, error) {
	host := defaultOpenAPICallbackHost
	port := defaultOpenAPICallbackPort
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--host":
			if i+1 >= len(args) {
				return "", 0, fmt.Errorf("--host requires a value")
			}
			host = args[i+1]
			i++
		case "--port":
			if i+1 >= len(args) {
				return "", 0, fmt.Errorf("--port requires a value")
			}
			parsed, err := parseIntStrict(args[i+1])
			if err != nil || parsed <= 0 {
				return "", 0, fmt.Errorf("--port must be a positive integer")
			}
			port = parsed
			i++
		default:
			return "", 0, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	return host, port, nil
}

func parseOpenAPILoginFlags(args []string) (string, string, string, string, int, time.Duration, bool, error) {
	redirectURI := ""
	scope := openapi.DefaultScopes
	state := newOAuthState()
	host := defaultOpenAPICallbackHost
	port := defaultOpenAPICallbackPort
	timeout := 10 * time.Minute
	noOpen := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--redirect-uri":
			if i+1 >= len(args) {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--redirect-uri requires a value")
			}
			redirectURI = args[i+1]
			i++
		case "--scope":
			if i+1 >= len(args) {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--scope requires a value")
			}
			scope = args[i+1]
			i++
		case "--state":
			if i+1 >= len(args) {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--state requires a value")
			}
			state = args[i+1]
			i++
		case "--host":
			if i+1 >= len(args) {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--host requires a value")
			}
			host = args[i+1]
			i++
		case "--port":
			if i+1 >= len(args) {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--port requires a value")
			}
			parsed, err := parseIntStrict(args[i+1])
			if err != nil || parsed <= 0 {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--port must be a positive integer")
			}
			port = parsed
			i++
		case "--timeout":
			if i+1 >= len(args) {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--timeout requires seconds")
			}
			seconds, err := parseIntStrict(args[i+1])
			if err != nil || seconds <= 0 {
				return "", "", "", "", 0, 0, false, fmt.Errorf("--timeout must be a positive integer")
			}
			timeout = time.Duration(seconds) * time.Second
			i++
		case "--browser":
			noOpen = false
		case "--no-open":
			noOpen = true
		default:
			return "", "", "", "", 0, 0, false, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	return redirectURI, scope, state, host, port, timeout, noOpen, nil
}

func defaultOpenAPIRedirectURI() string {
	return fmt.Sprintf("http://%s:%d/callback", defaultOpenAPICallbackHost, defaultOpenAPICallbackPort)
}

func writeOpenAPICallbackPage(w http.ResponseWriter, title string, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>DidaCLI OAuth</title>
  <style>
    :root {
      color-scheme: light;
      --bg: #f5f7fb;
      --panel: #ffffff;
      --text: #111827;
      --muted: #4b5563;
      --border: #dbe3f0;
      --accent: #0f766e;
      --accent-soft: #ccfbf1;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: grid;
      place-items: center;
      padding: 24px;
      background:
        radial-gradient(circle at top left, #dbeafe 0, transparent 32%%),
        radial-gradient(circle at bottom right, #ccfbf1 0, transparent 30%%),
        var(--bg);
      color: var(--text);
      font-family: "Segoe UI", "Helvetica Neue", Arial, sans-serif;
    }
    .panel {
      width: min(560px, 100%%);
      padding: 28px;
      border: 1px solid var(--border);
      border-radius: 16px;
      background: var(--panel);
      box-shadow: 0 18px 48px rgba(15, 23, 42, 0.10);
    }
    .badge {
      display: inline-block;
      padding: 6px 10px;
      border-radius: 999px;
      background: var(--accent-soft);
      color: var(--accent);
      font-size: 12px;
      font-weight: 700;
      letter-spacing: 0.04em;
      text-transform: uppercase;
    }
    h1 {
      margin: 14px 0 10px;
      font-size: 28px;
      line-height: 1.15;
    }
    p {
      margin: 0;
      color: var(--muted);
      font-size: 15px;
      line-height: 1.6;
    }
    .actions {
      margin-top: 22px;
      display: flex;
      gap: 10px;
      flex-wrap: wrap;
    }
    button {
      border: 0;
      border-radius: 10px;
      padding: 10px 14px;
      background: var(--text);
      color: #fff;
      font: inherit;
      cursor: pointer;
    }
    .hint {
      margin-top: 16px;
      font-size: 13px;
    }
  </style>
</head>
<body>
  <main class="panel">
    <span class="badge">DidaCLI OAuth</span>
    <h1>%s</h1>
    <p>%s</p>
    <div class="actions">
      <button type="button" onclick="window.close()">Close this page</button>
    </div>
    <p class="hint">If this window does not close automatically, switch back to the terminal and continue there.</p>
  </main>
</body>
</html>`, title, message)
}

func openBrowserURL(target string) error {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("refusing to open non-http(s) URL")
	}
	switch runtime.GOOS {
	case "windows":
		// Use rundll32 url.dll,FileProtocolHandler first because it passes the URL
		// directly as an argv element without shell metacharacter (&, |, ;) parsing.
		// Fallback to PowerShell with single-quoted literal escaping.
		psEscaped := strings.ReplaceAll(target, "'", "''")
		commands := []*exec.Cmd{
			exec.Command("rundll32", "url.dll,FileProtocolHandler", target),
			exec.Command("powershell", "-NoProfile", "-Command", fmt.Sprintf("Start-Process -FilePath '%s'", psEscaped)),
		}
		var errs []string
		for _, cmd := range commands {
			if err := cmd.Start(); err == nil {
				return nil
			} else {
				errs = append(errs, err.Error())
			}
		}
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	case "darwin":
		return exec.Command("open", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}
