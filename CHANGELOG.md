# Changelog

All notable changes to DidaCLI are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Version numbers follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [v0.2.11] - 2026-11-29

### Added
- `dida task update --occurrence <time> --start <time> [--due <time>]` to
  reschedule a single occurrence ("only this cycle") of a recurring task via
  an atomic `POST /batch/task` (`update` series via `exDate` or head advance
  + `add` detached instance linked via `repeatTaskId`), failing closed without
  ever falling back to a whole-series update (`#35`, `#36`).
- `dida upgrade --dry-run` and `dida upgrade --version vX.Y.Z` for safe update
  previews and pinned upgrades/rollbacks, plus `checksums.txt` fallback when
  the GitHub REST API is rate-limited and `DIDA_DOWNLOAD_BASE` mirror support
  across `dida upgrade`, `install.sh`, `install.ps1`, and `npm/scripts/install.js` (`#37`).
- Optional automated Homebrew tap and Scoop bucket sync in the release workflow
  when `HOMEBREW_TAP_TOKEN` or `SCOOP_BUCKET_TOKEN` secrets are configured (`#37`).
- Property-based and invariant regression test suites covering RRULE temporal
  algebra, CLI flag-swallowing across all write parsers, semver ordering,
  normalization idempotency, security counterexamples, and cross-package guard
  tests (`rootCommands` parity, zero external Go deps, channel isolation) (`#37`, `#39`).
- Short-TTL local sync snapshot cache (`DIDA_SYNC_CACHE_TTL`, default `10s`,
  credential-fingerprinted, atomic `0600` persistence, immediately invalidated
  on writes/auth changes and bypassed by `sync all`, `doctor --verify`, and
  `--occurrence`) plus `DIDA_JSON_COMPACT=1` minified JSON output for lower
  agent token overhead (`#38`).
- Official MCP `tools/list` catalog cache honoring server-reported `_meta.ttlMs`
  (`DIDA_MCP_TOOLS_CACHE=0` disables), isolated by credential fingerprint and URL (`#39`).

### Fixed
- Safety flags (`--dry-run`, `--yes`, `--json`, `--help`) are no longer
  swallowed as values for preceding task, project, folder, tag, column,
  comment, attachment, closed-list, or upgrade flags, and unknown flag typos
  are no longer accepted as positional names or search queries.
- `task update` no longer injects a default `timeZone` when `--timezone` is
  omitted, and explicit invalid IANA timezone names now fail validation.
- Multi-channel reminder coordination (`account verify` and `task create/update
  --reminder`) now supports `DIDA365_OPENAPI_TOKEN` in addition to saved OAuth
  tokens, runs `account verify` channel checks in parallel, preserves cached
  project fingerprints on transient sync failures, binds cached identity matches
  to active credential fingerprints, and omits `remindersApplied` when the
  OpenAPI reminder step fails.
- Hardened core CLI/client invariants discovered in audit:
  - Atomic temp-file + rename writes in `TokenStore.Save` and `identity.Store.Save`.
  - Strict `dida365.com` domain check in Playwright browser cookie capture.
  - Cryptographic `crypto/rand` OAuth `state`, non-empty state enforcement,
    loopback `--host` validation, synchronous callback listener bind error
    reporting, and shell-safe Windows OAuth browser launching.
  - Reject non-object `--args-json` (such as `null`) in Official MCP commands
    to prevent nil-map panics, raise SSE scanner buffer to 16 MiB and flush
    EOF-terminated SSE frames.
  - Path traversal/host injection guards in `raw get` and URL path escaping in
    `ClosedItems`, download size limit in `DownloadTaskAttachment`, CRLF
    sanitization in multipart headers, strict ISO-8601 duration checks in
    `normalizeReminder`, `id2error` failure detection across all Web API batch
    mutations, non-null JSON arrays for empty quadrants, and strip auth/cookie
    headers on cross-host or HTTPS-downgrade redirects.
  - Atomic binary staging in `install.sh`, `npm/scripts/install.js`, and
    `dida upgrade`, retry + rename-aside handling in `install.ps1`, parallel
    checksum/archive download + `http://` mirror support in `npm/scripts/install.js`,
    and exact PID matching with retries in the Windows deferred upgrade script.
- npm release jobs now wait for the official registry to expose the tagged
  version and update `latest`, instead of treating an asynchronous
  `npm publish` request as immediately installable.

### Changed
- Homebrew and Scoop templates now track the checksum-verified `v0.2.10`
  release assets.

## [v0.2.10] - 2026-10-23

### Changed
- npm release publishing now uses GitHub Actions OIDC only; the long-lived
  `NPM_TOKEN` fallback path was removed.
- The agent-plugin installer now defaults to the GitHub marketplace source and
  accepts `--local` for checkout-based testing. It also verifies MCP
  registration and updates a newly bootstrapped CLI through the checksummed
  self-updater.

### Security
- Archive extraction now rejects oversized expanded binaries, and CI runs a
  bounded fuzz target against ZIP and tar.gz parsing.
- The security policy now provides an explicit private-report link and
  acknowledgement, triage, and coordinated-disclosure expectations.

## [v0.2.9] - 2026-10-23

### Fixed
- Windows self-upgrade now runs its deferred replacement script correctly and
  removes the temporary batch file without a false failure exit.

### Changed
- GitHub Release publication is no longer blocked by npm registry
  authentication; npm publication remains an independent downstream job.

## [v0.2.8] - 2026-10-23

### Fixed
- `task create/update --not-all-day` now sends `isAllDay` to the Web API.
- Web API task-field documentation now uses the same `isAllDay` mutation name.
- `openapi logout` now revokes saved OAuth tokens through
  `POST /oauth/revoke` before clearing local state.

### Changed
- Updated the build toolchain to Go 1.26.10, Staticcheck v0.8.2,
  govulncheck v1.9.0, and actionlint v1.7.12.
- Refreshed pinned GitHub Actions, CodeQL, Scorecard, Dependabot grouping, and
  the dependency/release security policy.

### Added
- `official call --dry-run` for safe preview of newly published MCP tools.
- Fixed read-only allowlisting for `official call`; writes and unrecognized
  future tools now require `--yes`.
- MCP `2026-07-28` stateless discovery and per-request metadata negotiation,
  with paginated tool discovery and legacy handshake fallback.
- `openapi call` for constrained access to newly documented REST endpoints.
- `DIDA365_OPENAPI_TOKEN` support for the OpenAPI personal-token flow added to
  the current official documentation.
- Agent Plugins 1.0.0 package for Codex plus a Claude Code native adapter and
  one-command install helpers for the DidaCLI skill and official Dida365 MCP
  server.

## [v0.2.7] - 2026-07-18

### Added
- `dida account whoami` / `dida account verify` bind and compare non-secret channel identities (`~/.dida-cli/identity.json`).
- Task `--start`/`--due` normalization to Dida UTC wire time; human-friendly `--reminder` forms (`30m`, `1h`, `at-start`).
- Coordinated reminder writes: Web task body + OpenAPI reminders after identity match.
- Doctor reports real auth files (`cookie`, `official_mcp`, `openapi_oauth`) plus cached identity match.

### Fixed
- Avoid Web API `POST /batch/task` HTTP 500 on reminder fields by stripping reminders from Web payloads and applying them via OpenAPI.
- Reject multi-channel reminder writes when Web and OpenAPI project fingerprints disagree (prevents writing across accounts).

### Changed
- Require Go `1.26.5` (stdlib `crypto/tls` GO-2026-5856 / Encrypted Client Hello privacy fix).

### Docs
- Skill, agent-usage, commands, api-coverage, and channel guide document timed-reminder SOP and identity boundaries.

## [v0.2.6] - 2026-07-07

### Added
- `dida completion <bash|zsh|fish|powershell>` generates local shell completion scripts without requiring auth.
- `dida doctor --check-upgrade` reports GitHub Release update status in the normal doctor JSON/text diagnostic output.
- Staticcheck now runs through `make staticcheck`, CI, release validation, and `make release-check`.
- `make coverage-cli` prints the `internal/cli` coverage profile and function-level coverage summary.
- Website validation now keeps the GitHub Pages homepage aligned with the current release, npm install path, auth setup, schema discovery, task latest, completion, and security links.
- `scripts/update-packaging-templates.sh` regenerates Homebrew, Scoop, packaging README, and winget notes from GitHub Release checksums.
- `scripts/export-package-manager-repos.sh` exports repo-ready Homebrew tap and Scoop bucket layouts from the validated packaging templates.
- The GoReleaser decision record now documents why the hand-written release workflow remains in place through `v0.3.x`.
- Package-manager smoke preflight now checks exported Homebrew/Scoop layouts before external repository publication.
- winget submission preflight now checks the current release URL, package id, and local validation boundary before manifest generation.

### Changed
- `make release-check VERSION=vX.Y.Z` now runs tests, vet, govulncheck, and private-state scanning as part of the local release preflight.
- CI now cancels superseded runs on the same ref so stale checks do not compete with current verification.
- The GitHub Pages homepage now starts from the `v0.2.6` install/auth/verify/read workflow and avoids stale `+today` examples.
- Research audit docs now use `roadmap-completion-audit.md` as the single active checklist; the redundant prompt-to-artifact checklist and prose freshness gate were removed.
- `release-check` no longer runs roadmap/release-strategy prose validators, and repository governance validation now focuses on structural safety checks instead of README/release copy.
- OpenAPI write commands now use a single pre-auth dry-run boundary instead of repeating dry-run handling in authenticated execution paths.
- Package-manager template maintenance now has a tested generator in `make release-check`; external Homebrew tap and Scoop bucket publishing remain separate maintainer steps.
- Package-manager publishing prep now separates source templates, local export directories, and external repository creation.
- The release workflow now uploads a package-manager repo export artifact after GitHub Release checksums exist.
- Homebrew/Scoop publication docs now separate export validation from native install smoke and external repo creation.
- winget packaging notes now include the `winget validate --manifest` step and point maintainers at the preflight script.
- GoReleaser migration is deferred through `v0.3.x`; the current release workflow remains the release path until parity is proven.

### Tests
- CLI coverage increased from 43.9% to 61.3% with local tests for help output, task/project dry-run previews, sync-backed reads, Web API read wrappers, OpenAPI task dry-run previews, and OpenAPI read commands.

## [v0.2.5] - 2026-07-07

### Added
- `dida task latest` reads the latest synced tasks by creation time, with inbox alias support and compact JSON output.
- Release governance helpers validate semver tags, npm package version alignment, changelog sections, and generated GitHub Release notes before tag publishing.
- Dependabot monitors GitHub Actions and the npm wrapper package for dependency updates.

### Changed
- CI stores coverage profiles under `coverage/profile.txt` and runs coverage commands through Bash on all test runners for cross-platform consistency.
- Release notes generation is now a tested script instead of inline workflow logic.
- Changelog and npm package contents are now validated by reusable scripts in CI and release preflight.
- npm publishing now prefers Trusted Publishing/OIDC when `NPM_TOKEN` is absent, while retaining token auth as a fallback.
- The npm package now includes its own README so the npm registry page shows install and quick-start guidance.
- Repository governance files now have a CI-tested validator for README, npm README, PR template, issue forms, security policy, and contribution guide coverage.

### Fixed
- `dida task list --filter <invalid>` now returns a validation error before auth or sync loading.
- The public README no longer starts with internal agent metadata.

## [v0.2.4] - 2026-06-24

### Added
- `dida attachment download` — download existing task attachments via the Web API v1 download endpoint. Supports `--project`, `--task`, `--attachment`, `--output`, and `--force`. Uses atomic temp-file writes and refuses to overwrite local files by default.

### Fixed
- Release workflow shell lint issues are fixed for formatting, checksum generation, release notes, and npm smoke packaging.
- npm release authentication now fails with a clear registry error before GitHub release creation.

## [v0.2.3] - 2026-06-09

### Fixed
- Go formatting baseline now matches Linux CI `gofmt`.

## [v0.2.2] - 2026-06-09

### Added
- CI coverage for private-state checks, packaging metadata validation, release archive verification, workflow linting, cross-platform builds, Go vet, and vulnerability scanning.
- Release script tests for packaging metadata, private-state hygiene, archive shape, archive contents, and executable bits.
- npm installer offline tests for redirects, checksum matching, byte limits, retry handling, unsupported platforms, and asset parsing.

### Changed
- `dida upgrade` downloads the archive and checksum file concurrently, retries transient artifact downloads, enforces a 200 MiB artifact cap, and reports Windows deferred replacement as `status: "scheduled"`.
- The npm installer now retries transient downloads, enforces a 200 MiB response cap, and reports final download attempts in errors.
- Release workflow now builds six archives in parallel, verifies archive contents before publishing, smoke-tests the Linux binary, and skips npm publish when the package version already exists.

### Fixed
- Web API task, project, comment, column, folder, and tag commands now reject flag-like IDs before auth, API calls, or dry-run success output.
- OpenAPI and Official command wrappers now reject flag-like task and project IDs in local validation.
- Official habit check-in value parsing now rejects `NaN` and infinite values.
- Windows self-upgrade stages the replacement through a helper script instead of attempting to replace the running executable.
- Packaging and release scripts now clean temporary files on failure paths covered by the test suite.

## [v0.2.1] - 2026-05-12

### Added
- `dida upgrade` self-update command: checks GitHub Releases, downloads platform binary, verifies SHA-256, replaces executable
- `dida upgrade --check` mode for version query without install
- Download progress output on stderr during upgrade (percentage-based)
- npm auto-publish job in release workflow (publishes on tag push)
- `upgrade` registered in schema registry
- README safety note for dry-run previews, destructive confirmations, and token redaction
- Release workflow archive verification for all six build targets

### Changed
- Quick Start flow: `dida auth cookie set --token-stdin` is now primary; `--browser` is secondary
- Auth error hints now recommend `--token-stdin` instead of browser-only flow
- Interactive terminal hint when using `--token-stdin` (prompts for Ctrl+D/Ctrl+Z)
- `attachment quota` now fetches independent quota endpoints in parallel
- README install snippets now use copy-pasteable URLs and `upgrade --check` for post-install update checks
- npm installer now defaults to the GitHub Release tag that matches the npm package version

### Fixed
- Global `--json` is accepted before root `version` and `--help`
- CLI integer flags now reject trailing junk such as `--limit 10x`
- Auth commands now reject unknown flags instead of silently ignoring them
- `comment update --file` now fails validation because update does not attach files
- OpenAPI project and Official task commands now return local usage errors before auth errors
- Release workflow now validates tag checkout, checks archive contents, verifies binary version, and runs npm preflight before creating the GitHub release
- Private-state checks now cover untracked files, local DidaCLI credential filenames, common dumps, packet captures, and local absolute paths
- OpenAPI OAuth `ExchangeCode` now uses 30s timeout instead of `http.DefaultClient`
- OpenAPI OAuth error messages no longer leak raw response body (secret leakage prevention)
- Official MCP client now uses 60s timeout instead of `http.DefaultClient`
- `dida upgrade` now fails when `checksums.txt` is missing from release assets (previously skipped verification silently)
- Release notes template uses `__VER__` placeholder instead of generic `VERSION` to avoid unintended sed replacements
- Semver comparison in upgrade uses proper numeric comparison (fixes downgrade-as-upgrade bug)
- Web API client: regex patterns hoisted to package-level (avoids recompilation per call)

### Tests
- Added CLI regression tests for root global flags, auth unknown flags, comment update file rejection, strict integer parsing, and auth-before-validation ordering
- Added Web API coverage proving `AttachmentQuota` overlaps independent reads
- Upgrade integration tests: full flow mock, missing checksums failure, checksum mismatch failure
- Progress reader unit test
- config package: 0% to 83.3%
- officialmcp package: 39.9% to 85.0%
- openapi package: 49.6% to 82.7%
- model package: 62.9% to 91.0%
- auth package: 48.8% to 66.7%
- cli package: 32.3% to 37.8%
- webapi package: 80.5% to 84.2%

## [v0.2.0] - 2026-05-10

Major milestone: complete three-channel support with OpenAPI OAuth.

### Added
- OpenAPI OAuth browser login flow with `openapi login --browser`
- OpenAPI callback listener with loopback host validation
- OpenAPI token persistence and status via `openapi status`
- OpenAPI project/task/focus/habit command wrappers with local dry-run
- Compact schema index for faster agent command discovery
- Channel selection guide for choosing between Web API / MCP / OpenAPI
- OpenAPI setup documentation (English and Chinese)

### Fixed
- OAuth callback error handling and browser login hardening
- Schema discovery and OAuth browser error messages

### Docs
- OpenAPI live verification evidence
- Agent channel alignment guidance

## [v0.1.16] - 2026-05-09

Packaging fixes and distribution hardening.

### Fixed
- Homebrew binary path in release archive
- npm installer checksum resolution
- Auth error messages now point to browser login
- OpenAPI login recommends browser flow

### Docs
- npm installer environment variable documentation
- Scoop archive layout verification
- Official MCP dry-run warning for `official call`

## [v0.1.15] - 2026-05-08

Schema and help quality improvements.

### Added
- Comment attachment live smoke evidence
- Schema coverage for all commands

### Fixed
- Dry-run flag advertised in schema metadata
- Help flags no longer trigger write side-effects
- Task and comment subcommand help display

## [v0.1.14] - 2026-05-07

### Fixed
- Agent context help output

## [v0.1.13] - 2026-05-06

### Added
- Outline mode for `agent context` -- returns task ID references with deduplicated taskIndex for lower token usage

## [v0.1.12] - 2026-05-05

OpenAPI foundation and documentation index.

### Added
- OpenAPI auth schema entries for `openapi login/auth-url/exchange-code`
- OpenAPI login timeout details in error output
- Documentation index at `docs/README.md`

### Fixed
- Official MCP task update wrapping

### Docs
- Winget packaging notes
- Attachment quota blocker documentation

## [v0.1.10] - 2026-05-03

Comment attachment upload support.

### Added
- `comment create --file <path>` for multipart attachment upload
- Attachment quota check before upload
- Verified comment attachment flow with live smoke tests

## [v0.1.8] - 2026-04-30

Official MCP token management.

### Added
- `official token set/status/clear` for local official token config
- Token persistence under `~/.dida-cli/`

## [v0.1.5] - 2026-04-26

Doctor verification and packaging.

### Added
- `doctor --verify` endpoint verification
- Raw probe error detail exposure
- Package manager templates (Homebrew, Scoop)

### Fixed
- npm Unix wrapper stability
- Schema auth metadata accuracy

## [v0.1.0] - 2026-04-20

Initial release.

### Features
- Web API channel with browser cookie auth
- Task CRUD: today, list, search, upcoming, create, update, complete, delete, move
- Project / folder / tag / column / comment management
- Completed history, closed history, trash browsing
- Pomodoro and habit reads
- Sharing, calendar, statistics, templates, search metadata
- `raw get` read-only probe
- `schema list/show` for machine-readable command discovery
- `agent context` for compact agent context packs
- `sync all/checkpoint` for full and incremental sync
- `--json` output with consistent envelope `{ ok, command, meta, data, error }`
- `--dry-run` for all write commands
- `--yes` required for destructive operations
- Token redaction in output
- GitHub Actions CI (test, vet, govulncheck)
- Tag-triggered release workflow with six-platform binaries
- Install scripts for macOS, Linux, and Windows
- MIT License

[Unreleased]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.11...HEAD
[v0.2.11]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.10...v0.2.11
[v0.2.10]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.9...v0.2.10
[v0.2.9]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.8...v0.2.9
[v0.2.8]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.7...v0.2.8
[v0.2.7]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.6...v0.2.7
[v0.2.6]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.5...v0.2.6
[v0.2.5]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.4...v0.2.5
[v0.2.4]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.3...v0.2.4
[v0.2.3]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.2...v0.2.3
[v0.2.2]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.1...v0.2.2
[v0.2.1]: https://github.com/DeliciousBuding/dida-cli/compare/v0.2.0...v0.2.1
[v0.2.0]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.16...v0.2.0
[v0.1.16]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.15...v0.1.16
[v0.1.15]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.14...v0.1.15
[v0.1.14]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.13...v0.1.14
[v0.1.13]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.12...v0.1.13
[v0.1.12]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.10...v0.1.12
[v0.1.10]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.8...v0.1.10
[v0.1.8]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.5...v0.1.8
[v0.1.5]: https://github.com/DeliciousBuding/dida-cli/compare/v0.1.0...v0.1.5
[v0.1.0]: https://github.com/DeliciousBuding/dida-cli/releases/tag/v0.1.0
