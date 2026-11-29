package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
)

var versionFromBuild = "dev"

type upgradeOptions struct {
	CheckOnly     bool
	DryRun        bool
	TargetVersion string
}

func parseUpgradeFlags(args []string) (upgradeOptions, error) {
	opts := upgradeOptions{}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--check":
			opts.CheckOnly = true
		case "--dry-run":
			opts.DryRun = true
		case "--version":
			v, err := requireFlagValue(args, i+1, "--version", "a release tag such as v0.2.10")
			if err != nil {
				return opts, err
			}
			opts.TargetVersion = strings.TrimSpace(v)
			i++
		default:
			return opts, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	return opts, nil
}

func runUpgrade(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if hasHelpFlag(args) {
		printUpgradeHelp(stdout)
		return 0
	}

	opts, err := parseUpgradeFlags(args)
	if err != nil {
		return failTyped("upgrade", "validation", err.Error(), "run: dida upgrade --help", jsonOut, stdout, stderr)
	}

	metadataClient := &http.Client{Timeout: metadataDownloadTimeout}
	artifactClient := &http.Client{Timeout: artifactDownloadTimeout}
	current := versionFromBuild

	installMethod, installHint := currentInstallMethod()

	var release *githubRelease
	var info upgradeInfo
	if opts.TargetVersion != "" {
		release, err = fetchReleaseByTag(opts.TargetVersion, resolveUpgradeDownloadBase())
		if err != nil {
			return failTyped("upgrade", "validation", err.Error(), "specify a release version like --version v0.2.10", jsonOut, stdout, stderr)
		}
		info = upgradeInfo{
			CurrentVersion: current,
			LatestVersion:  release.TagName,
			NeedsUpdate:    normalizeVersion(release.TagName) != normalizeVersion(current),
			ReleaseURL:     fmt.Sprintf("https://github.com/%s/releases/tag/%s", defaultRepo, release.TagName),
			Resolution:     "pinned_version",
		}
	} else {
		release, info, err = latestUpgradeMetadata(current, metadataClient)
		if err != nil {
			return failTyped("upgrade", "network", fmt.Sprintf("check for updates failed: %v", err), "check your internet connection and try again", jsonOut, stdout, stderr)
		}
	}

	if !info.NeedsUpdate {
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "upgrade", Data: info})
		}
		fmt.Fprintf(stdout, "Already up to date: %s\n", current)
		return 0
	}

	if opts.CheckOnly {
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "upgrade", Data: info})
		}
		fmt.Fprintf(stdout, "New version available: %s (current: %s)\n", release.TagName, current)
		fmt.Fprintf(stdout, "Run 'dida upgrade' to update.\n")
		return 0
	}

	asset, _ := findAsset(release)
	if asset == nil {
		return failTyped("upgrade", "not_found",
			fmt.Sprintf("no release asset found for %s/%s", runtime.GOOS, runtime.GOARCH),
			"check https://github.com/"+defaultRepo+"/releases", jsonOut, stdout, stderr)
	}
	checksumsAsset := findChecksumsAsset(release)
	if checksumsAsset == nil {
		return failTyped("upgrade", "checksum", "checksums.txt not found in release assets", "the release may be incomplete; try again later or download manually from "+info.ReleaseURL, jsonOut, stdout, stderr)
	}

	if opts.DryRun {
		plan := map[string]any{
			"dry_run":          true,
			"current_version":  current,
			"target_version":   release.TagName,
			"needs_update":     info.NeedsUpdate,
			"resolution":       info.Resolution,
			"install_method":   installMethod,
			"upgrade_hint":     installHint,
			"asset":            asset.Name,
			"download_url":     asset.BrowserDownloadURL,
			"checksums_url":    checksumsAsset.BrowserDownloadURL,
			"release_url":      info.ReleaseURL,
			"platform":         runtime.GOOS + "/" + runtime.GOARCH,
			"deferred_replace": runtime.GOOS == "windows",
		}
		if jsonOut {
			return writeJSON(stdout, envelope{OK: true, Command: "upgrade", Data: plan})
		}
		fmt.Fprintf(stdout, "Dry run: would upgrade %s -> %s using %s (install: %s)\n", current, release.TagName, asset.Name, installMethod)
		return 0
	}

	if !jsonOut {
		fmt.Fprintf(stdout, "Downloading %s (%s -> %s)...\n", asset.Name, current, release.TagName)
	}

	var progressWriter io.Writer
	if !jsonOut {
		progressWriter = stderr
	}

	type downloadResult struct {
		kind string
		data []byte
		err  error
	}
	downloadCtx, cancelDownloads := context.WithCancel(context.Background())
	defer cancelDownloads()
	results := make(chan downloadResult, 2)
	go func() {
		data, err := downloadBytesProgressContext(downloadCtx, artifactClient, asset.BrowserDownloadURL, progressWriter)
		results <- downloadResult{kind: "archive", data: data, err: err}
	}()
	go func() {
		data, err := downloadBytesProgressContext(downloadCtx, artifactClient, checksumsAsset.BrowserDownloadURL, nil)
		results <- downloadResult{kind: "checksums", data: data, err: err}
	}()

	var archiveData []byte
	var checksums []byte
	for completed := 0; completed < 2; completed++ {
		result := <-results
		if result.err != nil {
			cancelDownloads()
			if result.kind == "checksums" {
				return failTyped("upgrade", "download", fmt.Sprintf("download checksums.txt failed: %v", result.err), "", jsonOut, stdout, stderr)
			}
			return failTyped("upgrade", "download", fmt.Sprintf("download failed: %v", result.err), "try again or download manually from "+info.ReleaseURL, jsonOut, stdout, stderr)
		}
		switch result.kind {
		case "archive":
			archiveData = result.data
		case "checksums":
			checksums = result.data
		}
	}
	cancelDownloads()

	if !jsonOut {
		fmt.Fprintln(stdout, "Verifying checksum...")
	}
	if err := verifyChecksum(archiveData, checksums, asset.Name); err != nil {
		return failTyped("upgrade", "checksum", err.Error(), "the download may be corrupted; try again", jsonOut, stdout, stderr)
	}

	if !jsonOut {
		fmt.Fprintln(stdout, "Extracting binary...")
	}
	binary, err := extractBinary(archiveData, asset.Name)
	if err != nil {
		return failTyped("upgrade", "extract", fmt.Sprintf("extract failed: %v", err), "", jsonOut, stdout, stderr)
	}

	if !jsonOut {
		fmt.Fprintln(stdout, "Installing...")
	}
	replace, err := replaceBinaryForUpgrade(binary)
	if err != nil {
		return failTyped("upgrade", "install", fmt.Sprintf("replace binary failed: %v", err), "try running with elevated permissions or download manually", jsonOut, stdout, stderr)
	}

	if jsonOut {
		data := map[string]any{"previous_version": current, "new_version": release.TagName, "asset": asset.Name, "status": replace.Status}
		if replace.Message != "" {
			data["message"] = replace.Message
		}
		return writeJSON(stdout, envelope{
			OK: true, Command: "upgrade",
			Data: data,
		})
	}
	if replace.Status == "scheduled" {
		fmt.Fprintf(stdout, "Update scheduled: %s -> %s\n", current, release.TagName)
		if replace.Message != "" {
			fmt.Fprintln(stdout, replace.Message)
		}
	} else {
		fmt.Fprintf(stdout, "Updated %s -> %s\n", current, release.TagName)
	}
	return 0
}
