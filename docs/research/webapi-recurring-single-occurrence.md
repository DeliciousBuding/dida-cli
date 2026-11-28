# Web API Recurring Single-Occurrence ("Only This Cycle") Reschedule Notes

Last updated: 2026-11-29  
Related issue: `#35`

## Summary

The Dida365 web client's "only this cycle" (`single`) reschedule action does **not** call a dedicated single-occurrence endpoint. Instead, it mutates the account through a single atomic `POST /api/v2/batch/task` request containing both:

1. `update`: the existing recurring series task (full task object, preserving untouched fields), and
2. `add`: a newly generated detached single-occurrence task linked back to the series via `repeatTaskId`.

## Observed Web Client Mechanics

From the Dida365 web client recurrence handlers (`repeatChangeKey === "single"`):

- **Detached exception instance (`add`)**:
  - Generates a fresh 24-hex task `id`.
  - Clones metadata from the recurring series task (`projectId`, `title`, `content`, `desc`, `priority`, `tags`, `items`, `isAllDay`, `isFloating`, `timeZone`, etc.) and applies the rescheduled `startDate` / `dueDate` (and any user-supplied per-occurrence field overrides).
  - Sets `status: 0`, `repeatTaskId: <seriesTaskId>`, and `exDate: []`.
  - Removes `repeatFlag`, `repeatFrom`, `repeatFirstDate`, and `repeat` so the exception instance is non-recurring.
- **Original recurring series (`update`)**:
  - **Future occurrence** (the targeted occurrence is strictly after the series task's current `startDate`):
    - Keeps the series `startDate` and `dueDate` unchanged.
    - Appends the original occurrence date as a `YYYYMMDD` string (evaluated in the task's timezone) to `exDate` (deduplicated).
    - If `repeatFlag` contains `COUNT=N`, decrements `COUNT` to `max(N-1, 1)`.
  - **Current/head occurrence** (`isRepeatSelf`, i.e., the targeted occurrence matches the series task's current `startDate`):
    - Advances the series `startDate` and `dueDate` (preserving original duration) to the next valid non-excluded occurrence in the series (skipping any dates already present in `exDate`).
    - Keeps existing `exDate` entries intact.
    - If `repeatFlag` contains `COUNT=N`, decrements `COUNT` to `max(N-1, 1)`.
- **Full-object update & concurrency constraint on `POST /batch/task`**:
  - Live probes on 2026-11-29 confirmed that sending a sparse `update` payload (for example, only `id`, `projectId`, and `title`) to `POST /api/v2/batch/task` clears omitted date/recurrence fields (`startDate`, `dueDate`, `repeatFlag`) on the server.
  - Live probes on 2026-11-29 also confirmed that `POST /api/v2/batch/task` uses last-write-wins semantics and does **not** enforce server-side optimistic concurrency on `etag` (submitting a stale `etag` still returned HTTP 200 with empty `id2error` and a newly assigned `etag`). Avoid running concurrent single-occurrence updates against the same recurring task.
  - Therefore, single-occurrence rescheduling **must** read the current task from `GET /batch/check/0`, deep-clone its raw fields, strip server-managed keys (`etag`, `modifiedTime`, `createdTime`, `creator`, `sortOrder`, `deleted`, `childIds`, `completedTime`, `completedUserId`, `commentCount`, `attendId`, `remindTime`), normalize any legacy reminder strings into Web `{id, trigger}` objects, and submit the merged series object alongside the added exception task.

## Explicit Safety Boundaries (Fail-Closed, Never Fall Back)

DidaCLI rejects `--occurrence` explicitly (returning a `validation` or `not_found` error with zero write requests) and **never** falls back to whole-series updates when:

- The task is not found in active sync, belongs to a different project, or is completed/deleted.
- The task has no `repeatFlag` or no `startDate`.
- The task uses completion-based recurrence (`repeatFrom == "2"`), which the web client itself disables for single-cycle edits.
- The rule uses unsupported proprietary extensions (such as `ERULE:` forgetting-curve rules, `TT_SKIP=HOLIDAY`, lunar/custom rules) or unsupported RFC 5545 clauses (`BYSETPOS`, ordinal `BYDAY` on `WEEKLY`, etc.).
- `--occurrence` does not match an active occurrence of the rule (wrong weekday/date, wrong wall-clock time on timed tasks, before current `startDate`, beyond `COUNT`/`UNTIL`, or already present in `exDate`).
- `--occurrence` is the final remaining occurrence of a bounded series (`COUNT=1` or past `UNTIL`) with no subsequent occurrence to advance the series head to.
- `--occurrence` is combined with `--repeat`, `--repeat-from`, or `--repeat-flag`, or omits both `--start` and `--due`.

## Reversible Live Verification (2026-11-29)

Verified against live CN Web API (`https://api.dida365.com/api/v2`) using a disposable weekly recurring task (`RRULE:FREQ=WEEKLY;WKST=MO;INTERVAL=1;BYDAY=MO`, `09:00–10:00` `Asia/Shanghai`, `repeatFrom: "0"`):

1. Created disposable recurring series starting `2026-12-07T09:00:00+08:00`.
2. Ran `dida task update <series-id> --project <inbox-id> --occurrence 2026-12-07T09:00:00+08:00 --start 2026-12-08T10:00:00+08:00 --due 2026-12-08T11:00:00+08:00 --dry-run --json` → verified `seriesAction: "advance_series_head"` and `nextSeriesStart: "2026-12-14T01:00:00.000+0000"`.
3. Executed without `--dry-run` → HTTP 200 with empty `id2error`; read-back via `dida task get` confirmed:
   - Series advanced to `2026-12-14 09:00–10:00`, preserving `repeatFlag` and `content`.
   - Detached exception task existed at `2026-12-08 10:00–11:00` with `status: 0`, empty `repeatFlag`, and `repeatTaskId == <series-id>`.
4. Executed future-occurrence reschedule (`2026-12-21T09:00:00+08:00` → `2026-12-22 14:00–15:00`) → HTTP 200; read-back confirmed:
   - Series remained at `2026-12-14 09:00–10:00` with `exDate: ["20261221"]`.
   - Second detached exception task existed at `2026-12-22 14:00–15:00` with `status: 0` and `repeatTaskId == <series-id>`.
5. Retried `--occurrence 2026-12-21T09:00:00+08:00` → rejected locally after sync read with `error.type == "validation"` (`already excluded`, `exDate contains 20261221`), zero write requests sent.
6. Deleted the disposable series and both detached exception tasks via `dida task delete --yes`; confirmed zero residual tasks.
