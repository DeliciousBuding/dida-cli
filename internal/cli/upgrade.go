package cli

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultRepo             = "DeliciousBuding/dida-cli"
	githubAPIBase           = "https://api.github.com"
	githubWebBase           = "https://github.com"
	metadataDownloadTimeout = 30 * time.Second
	artifactDownloadTimeout = 120 * time.Second
	artifactDownloadMax     = 200 << 20
	artifactDownloadRetries = 2
	maxRetryAfterDelay      = 15 * time.Second
	maxMetadataBytes        = 2 << 20
)

var releasesLatestURL = githubAPIBase + "/repos/" + defaultRepo + "/releases/latest"
var releasesLatestChecksumsURL = githubWebBase + "/" + defaultRepo + "/releases/latest/download/checksums.txt"
var releasesDownloadBaseURL = githubWebBase + "/" + defaultRepo + "/releases/download"
var scheduleWindowsReplacement = scheduleWindowsReplacementCommand
var artifactDownloadRetryDelay = 200 * time.Millisecond
var replaceBinaryForUpgrade = replaceBinary
var artifactBinaryMax int64 = 200 << 20

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type upgradeInfo struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	NeedsUpdate    bool   `json:"needs_update"`
	ReleaseURL     string `json:"release_url"`
	Resolution     string `json:"resolution,omitempty"`
}

type githubAPIStatusError struct {
	status int
}

func (e githubAPIStatusError) Error() string {
	return fmt.Sprintf("GitHub API returned HTTP %d", e.status)
}

func fetchLatestReleaseForVersion(httpClient *http.Client, version string) (*githubRelease, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: metadataDownloadTimeout}
	}
	req, err := http.NewRequest("GET", releasesLatestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "DidaCLI/"+strings.TrimSpace(version))

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, githubAPIStatusError{status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read release: %w", err)
	}
	if len(body) > maxMetadataBytes {
		return nil, fmt.Errorf("release metadata exceeds %d bytes", maxMetadataBytes)
	}
	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, fmt.Errorf("decode release: %w", err)
	}
	if strings.TrimSpace(release.TagName) == "" {
		return nil, fmt.Errorf("release metadata missing tag_name")
	}
	return &release, nil
}

// fetchLatestReleaseFromChecksums resolves the latest release tag and asset URLs
// directly from GitHub's /releases/latest/download/checksums.txt redirect without
// consuming the GitHub REST API unauthenticated rate limit (60 req/hr per IP).
func fetchLatestReleaseFromChecksums(httpClient *http.Client, version string) (*githubRelease, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: metadataDownloadTimeout}
	}
	req, err := http.NewRequest("GET", releasesLatestChecksumsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build checksums request: %w", err)
	}
	req.Header.Set("User-Agent", "DidaCLI/"+strings.TrimSpace(version))
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch latest checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("checksums endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read latest checksums: %w", err)
	}
	if len(body) > maxMetadataBytes {
		return nil, fmt.Errorf("latest checksums exceeds %d bytes", maxMetadataBytes)
	}
	return parseReleaseFromChecksums(body, releasesDownloadBaseURL)
}

func parseReleaseFromChecksums(checksums []byte, downloadBase string) (*githubRelease, error) {
	base := strings.TrimRight(downloadBase, "/")
	var tag string
	var assets []githubAsset
	seen := map[string]bool{}
	for _, line := range strings.Split(string(checksums), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			continue
		}
		name := parts[1]
		if !strings.HasPrefix(name, "dida_v") {
			continue
		}
		rest := strings.TrimPrefix(name, "dida_")
		idx := strings.IndexByte(rest, '_')
		if idx <= 1 {
			continue
		}
		candidateTag := rest[:idx]
		if tag == "" {
			tag = candidateTag
		} else if candidateTag != tag {
			continue
		}
		if !seen[name] {
			seen[name] = true
			assets = append(assets, githubAsset{
				Name:               name,
				BrowserDownloadURL: fmt.Sprintf("%s/%s/%s", base, tag, name),
			})
		}
	}
	if tag == "" || len(assets) == 0 {
		return nil, fmt.Errorf("could not resolve release tag from checksums.txt")
	}
	assets = append(assets, githubAsset{
		Name:               "checksums.txt",
		BrowserDownloadURL: fmt.Sprintf("%s/%s/checksums.txt", base, tag),
	})
	return &githubRelease{TagName: tag, Assets: assets}, nil
}

func fetchReleaseByTag(tag string, downloadBase string) (*githubRelease, error) {
	normalized := strings.TrimSpace(tag)
	if normalized == "" {
		return nil, fmt.Errorf("version tag must not be empty")
	}
	if !strings.HasPrefix(normalized, "v") {
		normalized = "v" + normalized
	}
	if !isStrictReleaseTag(normalized) {
		return nil, fmt.Errorf("invalid version %q (expected vX.Y.Z)", tag)
	}
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	assetName := fmt.Sprintf("dida_%s_%s_%s%s", normalized, runtime.GOOS, runtime.GOARCH, ext)
	base := strings.TrimRight(downloadBase, "/")
	return &githubRelease{
		TagName: normalized,
		Assets: []githubAsset{
			{
				Name:               assetName,
				BrowserDownloadURL: fmt.Sprintf("%s/%s/%s", base, normalized, assetName),
			},
			{
				Name:               "checksums.txt",
				BrowserDownloadURL: fmt.Sprintf("%s/%s/checksums.txt", base, normalized),
			},
		},
	}, nil
}

func isStrictReleaseTag(tag string) bool {
	if !strings.HasPrefix(tag, "v") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, ch := range part {
			if ch < '0' || ch > '9' {
				return false
			}
		}
	}
	return true
}

func shouldFallbackToChecksums(err error) bool {
	var apiErr githubAPIStatusError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.status == http.StatusForbidden ||
		apiErr.status == http.StatusTooManyRequests ||
		apiErr.status >= http.StatusInternalServerError
}

func latestUpgradeMetadata(current string, httpClient *http.Client) (*githubRelease, upgradeInfo, error) {
	release, apiErr := fetchLatestReleaseForVersion(httpClient, current)
	resolution := "github_api"
	if apiErr != nil {
		if !shouldFallbackToChecksums(apiErr) {
			return nil, upgradeInfo{}, apiErr
		}
		// Fall back to checksums.txt redirect when the GitHub REST API is rate-limited
		// (403/429) or returning 5xx (matches install.sh / install.ps1 / npm install.js).
		fallbackRelease, fbErr := fetchLatestReleaseFromChecksums(httpClient, current)
		if fbErr != nil {
			return nil, upgradeInfo{}, apiErr
		}
		release = fallbackRelease
		resolution = "checksums_fallback"
	}
	info := upgradeInfo{
		CurrentVersion: current,
		LatestVersion:  release.TagName,
		NeedsUpdate:    isNewer(release.TagName, current),
		ReleaseURL:     fmt.Sprintf("https://github.com/%s/releases/tag/%s", defaultRepo, release.TagName),
		Resolution:     resolution,
	}
	return release, info, nil
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	return v
}

func isNewer(latest, current string) bool {
	l := normalizeVersion(latest)
	c := normalizeVersion(current)
	if l == "" || c == "" {
		return false
	}
	if c == "dev" {
		return true
	}
	return compareSemver(l, c) > 0
}

func compareSemver(a, b string) int {
	ap := parseSemverParts(a)
	bp := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if ap[i] > bp[i] {
			return 1
		}
		if ap[i] < bp[i] {
			return -1
		}
	}
	return 0
}

func parseSemverParts(v string) [3]int {
	var parts [3]int
	fields := strings.SplitN(v, ".", 3)
	for i, f := range fields {
		if i >= 3 {
			break
		}
		n := 0
		for _, ch := range f {
			if ch >= '0' && ch <= '9' {
				n = n*10 + int(ch-'0')
			} else {
				break
			}
		}
		parts[i] = n
	}
	return parts
}

func findAsset(release *githubRelease) (*githubAsset, string) {
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	name := fmt.Sprintf("dida_%s_%s_%s%s", release.TagName, runtime.GOOS, runtime.GOARCH, ext)
	for _, asset := range release.Assets {
		if asset.Name == name {
			return &asset, release.TagName
		}
	}
	return nil, ""
}

func findChecksumsAsset(release *githubRelease) *githubAsset {
	for _, asset := range release.Assets {
		if asset.Name == "checksums.txt" {
			return &asset
		}
	}
	return nil
}

func downloadBytesProgress(httpClient *http.Client, url string, progress io.Writer) ([]byte, error) {
	return downloadBytesProgressContext(context.Background(), httpClient, url, progress)
}

func downloadBytesProgressContext(ctx context.Context, httpClient *http.Client, url string, progress io.Writer) ([]byte, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: artifactDownloadTimeout}
	}

	var lastErr error
	for attempt := 0; attempt <= artifactDownloadRetries; attempt++ {
		data, err := downloadBytesProgressOnce(ctx, httpClient, url, progress)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if ctx.Err() != nil || attempt == artifactDownloadRetries || !isRetryableDownloadError(err) {
			return nil, err
		}
		delay := retryDelayForDownloadError(err, attempt)
		if delay <= 0 {
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func downloadBytesProgressOnce(ctx context.Context, httpClient *http.Client, url string, progress io.Writer) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, retryableDownloadError{err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, downloadHTTPError{status: resp.StatusCode, retryAfter: retryAfterDelay(resp.Header.Get("Retry-After"))}
	}
	if resp.ContentLength > artifactDownloadMax {
		return nil, fmt.Errorf("download exceeds %d bytes", artifactDownloadMax)
	}
	var reader io.Reader = io.LimitReader(resp.Body, artifactDownloadMax+1)
	if progress != nil && resp.ContentLength > 0 {
		reader = &progressReader{r: reader, total: resp.ContentLength, w: progress}
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, retryableDownloadError{err: err}
	}
	if len(data) > artifactDownloadMax {
		return nil, fmt.Errorf("download exceeds %d bytes", artifactDownloadMax)
	}
	return data, nil
}

type downloadHTTPError struct {
	status     int
	retryAfter time.Duration
}

func (e downloadHTTPError) Error() string {
	return fmt.Sprintf("download returned HTTP %d", e.status)
}

type retryableDownloadError struct {
	err error
}

func (e retryableDownloadError) Error() string {
	return e.err.Error()
}

func (e retryableDownloadError) Unwrap() error {
	return e.err
}

func isRetryableDownloadError(err error) bool {
	var httpErr downloadHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status == http.StatusTooManyRequests || httpErr.status >= 500
	}
	var retryable retryableDownloadError
	return errors.As(err, &retryable)
}

func retryDelayForDownloadError(err error, attempt int) time.Duration {
	var httpErr downloadHTTPError
	if errors.As(err, &httpErr) && httpErr.retryAfter > 0 {
		return httpErr.retryAfter
	}
	return artifactDownloadRetryDelay * time.Duration(1<<attempt)
}

func retryAfterDelay(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	seconds, err := parseIntStrict(value)
	if err == nil && seconds > 0 {
		delay := time.Duration(seconds) * time.Second
		if delay > maxRetryAfterDelay {
			return maxRetryAfterDelay
		}
		return delay
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	delay := time.Until(when)
	if delay < 0 {
		return 0
	}
	if delay > maxRetryAfterDelay {
		return maxRetryAfterDelay
	}
	return delay
}

type progressReader struct {
	r       io.Reader
	w       io.Writer
	total   int64
	read    int64
	lastPct int
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	p.read += int64(n)
	pct := int(p.read * 100 / p.total)
	if pct != p.lastPct && pct%10 == 0 {
		fmt.Fprintf(p.w, "  %d%% (%d / %d bytes)\n", pct, p.read, p.total)
		p.lastPct = pct
	}
	return n, err
}

func verifyChecksum(data []byte, checksums []byte, archiveName string) error {
	lines := strings.Split(string(checksums), "\n")
	for _, line := range lines {
		parts := strings.Fields(line)
		if len(parts) != 2 {
			continue
		}
		if parts[1] == archiveName {
			hash := sha256.Sum256(data)
			actual := hex.EncodeToString(hash[:])
			want := strings.ToLower(parts[0])
			if actual != want {
				return fmt.Errorf("checksum mismatch: got %s, want %s", actual, want)
			}
			return nil
		}
	}
	return fmt.Errorf("archive %q not found in checksums.txt", archiveName)
}

func extractBinary(data []byte, assetName string) ([]byte, error) {
	if strings.HasSuffix(assetName, ".zip") {
		return extractFromZip(data)
	}
	if strings.HasSuffix(assetName, ".tar.gz") {
		return extractFromTarGz(data)
	}
	return nil, fmt.Errorf("unsupported archive format: %s", assetName)
}

func extractFromZip(data []byte) ([]byte, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open zip: %w", err)
	}
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := filepath.Base(f.Name)
		if name == "dida" || name == "dida.exe" {
			if f.UncompressedSize64 > uint64(artifactBinaryMax) {
				return nil, fmt.Errorf(
					"archive binary %q expands to %d bytes, exceeds %d bytes",
					name,
					f.UncompressedSize64,
					artifactBinaryMax,
				)
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return readArchiveBinary(rc, int64(f.UncompressedSize64), name)
		}
	}
	return nil, fmt.Errorf("dida binary not found in zip archive")
}

func extractFromTarGz(data []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.FileInfo().IsDir() {
			continue
		}
		name := filepath.Base(hdr.Name)
		if name == "dida" || name == "dida.exe" {
			if hdr.Size < 0 || hdr.Size > artifactBinaryMax {
				return nil, fmt.Errorf(
					"archive binary %q expands to %d bytes, exceeds %d bytes",
					name,
					hdr.Size,
					artifactBinaryMax,
				)
			}
			return readArchiveBinary(tr, hdr.Size, name)
		}
	}
	return nil, fmt.Errorf("dida binary not found in tar.gz archive")
}

func readArchiveBinary(reader io.Reader, size int64, name string) ([]byte, error) {
	if size > artifactBinaryMax {
		return nil, fmt.Errorf(
			"archive binary %q expands to %d bytes, exceeds %d bytes",
			name,
			size,
			artifactBinaryMax,
		)
	}
	data, err := io.ReadAll(io.LimitReader(reader, artifactBinaryMax+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > artifactBinaryMax {
		return nil, fmt.Errorf(
			"archive binary %q exceeds %d bytes after extraction",
			name,
			artifactBinaryMax,
		)
	}
	return data, nil
}

type replaceResult struct {
	Status  string
	Message string
}

func replaceBinary(newBinary []byte) (replaceResult, error) {
	exePath, err := os.Executable()
	if err != nil {
		return replaceResult{}, fmt.Errorf("find executable: %w", err)
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return replaceResult{}, fmt.Errorf("resolve symlinks: %w", err)
	}

	if runtime.GOOS == "windows" {
		return replaceBinaryWindows(exePath, newBinary)
	}
	return replaceBinaryUnix(exePath, newBinary)
}

func replaceBinaryUnix(exePath string, newBinary []byte) (replaceResult, error) {
	dir := filepath.Dir(exePath)
	tmp, err := os.CreateTemp(dir, ".dida-upgrade-*")
	if err != nil {
		return replaceResult{}, fmt.Errorf("create temp binary: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	mode := os.FileMode(0o755)
	if info, statErr := os.Stat(exePath); statErr == nil && info.Mode().Perm() != 0 {
		mode = info.Mode().Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return replaceResult{}, fmt.Errorf("chmod temp binary: %w", err)
	}
	if _, err := tmp.Write(newBinary); err != nil {
		_ = tmp.Close()
		return replaceResult{}, fmt.Errorf("write new binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return replaceResult{}, fmt.Errorf("close new binary: %w", err)
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		return replaceResult{}, fmt.Errorf("replace binary: %w", err)
	}
	cleanup = false
	return replaceResult{Status: "installed"}, nil
}

// detectInstallMethod inspects the resolved executable path to identify
// whether the binary is managed by npm, Homebrew, Scoop, WinGet, or standalone.
func detectInstallMethod(exePath string) (method string, hint string) {
	norm := strings.ToLower(filepath.ToSlash(exePath))
	switch {
	case strings.Contains(norm, "/cellar/dida/") || strings.Contains(norm, "/homebrew/cellar/") || strings.Contains(norm, "/linuxbrew/"):
		return "homebrew", "brew upgrade dida"
	case strings.Contains(norm, "/scoop/apps/dida/"):
		return "scoop", "scoop update dida"
	case strings.Contains(norm, "/winget/packages/"):
		return "winget", "winget upgrade DeliciousBuding.DidaCLI"
	case strings.Contains(norm, "/node_modules/@delicious233/dida-cli/"):
		return "npm", "npm install -g @delicious233/dida-cli@latest"
	default:
		return "standalone", "dida upgrade"
	}
}

func currentInstallMethod() (string, string) {
	exePath, err := os.Executable()
	if err != nil {
		return "unknown", ""
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	return detectInstallMethod(exePath)
}

func resolveUpgradeDownloadBase() string {
	if override := strings.TrimSpace(os.Getenv("DIDA_DOWNLOAD_BASE")); override != "" {
		return strings.TrimRight(override, "/")
	}
	return strings.TrimRight(releasesDownloadBaseURL, "/")
}

func replaceBinaryWindows(exePath string, newBinary []byte) (replaceResult, error) {
	newPath := exePath + ".new"
	if err := os.WriteFile(newPath, newBinary, 0o755); err != nil {
		return replaceResult{}, fmt.Errorf("write new binary: %w", err)
	}
	scriptPath, err := writeWindowsReplacementScript(exePath, newPath, os.Getpid())
	if err != nil {
		os.Remove(newPath)
		return replaceResult{}, err
	}
	if err := scheduleWindowsReplacement(scriptPath); err != nil {
		os.Remove(newPath)
		os.Remove(scriptPath)
		return replaceResult{}, fmt.Errorf("schedule deferred replacement: %w", err)
	}
	return replaceResult{
		Status:  "scheduled",
		Message: "replacement will run after the current dida.exe process exits",
	}, nil
}

func writeWindowsReplacementScript(exePath string, newPath string, pid int) (string, error) {
	scriptPath := filepath.Join(os.TempDir(), fmt.Sprintf("dida-upgrade-%d-%d.cmd", pid, time.Now().UnixNano()))
	script := buildWindowsReplacementScript(exePath, newPath, scriptPath, pid)
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		return "", fmt.Errorf("write deferred replacement script: %w", err)
	}
	return scriptPath, nil
}

func buildWindowsReplacementScript(exePath string, newPath string, scriptPath string, pid int) string {
	return fmt.Sprintf(`@echo off
setlocal
set "TARGET=%s"
set "SOURCE=%s"
set "SELF=%s"
set "PID=%d"
set "TRIES=0"
:wait
tasklist /NH /FO CSV /FI "PID eq %%PID%%" 2>NUL | findstr /C:",""%%PID%%""," >NUL
if not errorlevel 1 (
  set /a TRIES+=1
  if %%TRIES%% GEQ 60 goto move_try
  timeout /T 1 /NOBREAK >NUL
  goto wait
)
set "TRIES=0"
:move_try
move /Y "%%SOURCE%%" "%%TARGET%%" >NUL 2>NUL
if errorlevel 1 (
  set /a TRIES+=1
  if %%TRIES%% GEQ 10 exit /B 1
  timeout /T 1 /NOBREAK >NUL
  goto move_try
)
(goto) 2>NUL & del "%%SELF%%" >NUL 2>NUL
`, batchSetValue(exePath), batchSetValue(newPath), batchSetValue(scriptPath), pid)
}

func batchSetValue(value string) string {
	return strings.ReplaceAll(value, "%", "%%")
}

func scheduleWindowsReplacementCommand(scriptPath string) error {
	cmd := exec.Command("cmd", "/C", "start", "", "/B", scriptPath)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
