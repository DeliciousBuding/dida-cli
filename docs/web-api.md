# Web API Notes

DidaCLI uses the Dida365 Web API because it exposes a broader account surface than the public Open API. The integration is intended for the operator's own account and should be treated as private API compatibility work.

For command-by-command implementation status, see [api-coverage.md](api-coverage.md).

## Base

```text
https://api.dida365.com/api/v2
https://api.dida365.com/api/v1
```

Most commands use v2. The webapp bundle also defines a legacy v1 client
exported as `_s`; DidaCLI uses it only for endpoints that were observed and
live-tested on v1, such as attachment quota reads.

Required headers:

```text
Cookie: t=<browser-cookie>
User-Agent: browser-like user agent
x-device: browser-like Dida device descriptor
```

## Read Endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/batch/check/0` | Full sync |
| `GET` | `/batch/check/{checkpoint}` | Incremental sync |
| `GET` | `/user/preferences/settings` | User settings |
| `GET` | `/user/preferences/settings?includeWeb=true` | User settings including Web-side preferences |
| `GET` | `/project/{projectId}/tasks` | Project task list |
| `POST` | `/task/activity/count/all` | Due-date activity counts with body `{"action":"T_DUE"}` |
| `GET` | `/column/project/{projectId}` | Kanban column list with names and sort order |
| `GET` | `/project/all/completed?...` | Completed tasks |
| `GET` | `/project/{projectIds|all}/closed?from={datetime}&to={datetime}&status={n}` | Closed-history items |
| `GET` | `/project/all/trash/page?from={cursor}` | Deleted tasks in trash |
| `GET` | `/user/preferences/pomodoro` | Pomodoro preferences |
| `GET` | `/pomodoros?from={millis}&to={millis}` | Pomodoro records |
| `GET` | `/pomodoros/timing?from={millis}&to={millis}` | Pomodoro timing records |
| `GET` | `/pomodoros/statistics/generalForDesktop` | Pomodoro statistics |
| `GET` | `/pomodoros/timeline?to={cursor}` | Pomodoro timeline |
| `GET` | `/pomodoros/task?projectId={projectId}&taskId={taskId}` | Task Pomodoro records |
| `GET` | `/user/preferences/habit?platform=web` | Habit preferences |
| `GET` | `/habits` | Habits |
| `GET` | `/habitSections` | Habit sections |
| `POST` | `/habitCheckins/query` | Habit check-ins with `habitIds` and optional `afterStamp` |
| `GET` | `/api/v1/attachment/isUnderQuota` | Attachment quota boolean |
| `GET` | `/api/v1/attachment/dailyLimit` | Attachment daily upload limit |
| `GET` | `/api/v1/attachment/{projectId}/{taskId}/{attachmentId}?action=download` | Download an existing task attachment |
| `GET` | `/user/preferences/dailyReminder` | Daily reminder preferences |
| `GET` | `/share/shareContacts` | Share contacts |
| `GET` | `/project/share/recentProjectUsers` | Recent project users |
| `GET` | `/project/{projectId}/shares` | Project share members |
| `GET` | `/project/{projectId}/share/check-quota` | Project share quota |
| `GET` | `/project/{projectId}/collaboration/invite-url` | Project invite-link state |
| `GET` | `/calendar/subscription` | Calendar subscriptions |
| `GET` | `/calendar/archivedEvent` | Archived calendar events |
| `GET` | `/calendar/third/accounts` | Third-party calendar accounts |
| `GET` | `/statistics/general` | General account statistics |
| `GET` | `/projectTemplates/all?timestamp={millis}` | Project templates |
| `GET` | `/search/all?keywords={query}` | Indexed search across tasks/comments |
| `GET` | `/user/status` | Account status |
| `GET` | `/user/profile` | Account profile |
| `GET` | `/user/sessions?lang={locale}` | Login sessions |

Observed CN full sync shape:

```text
projectProfiles
syncTaskBean.add
syncTaskBean.update
syncTaskBean.delete
projectGroups
tags
checkPoint
checks
filters
```

Completed query timestamps should use full datetime values:

```text
from=YYYY-MM-DD HH:mm:ss
to=YYYY-MM-DD HH:mm:ss
```

Date-only `from/to` values have produced HTTP 500 on the observed CN Web API.

Pomodoro range endpoints expect millisecond timestamps, not formatted datetime
strings. `dida pomo list` and `dida pomo timing` accept `YYYY-MM-DD` and convert
to the required millisecond range.

## Write Endpoints

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/batch/task` | Create, update, complete, delete tasks |
| `POST` | `/batch/taskProject` | Move tasks between projects |
| `POST` | `/batch/taskParent` | Set task parent/subtask relationship |
| `POST` | `/batch/project` | Create, update, delete projects |
| `POST` | `/batch/projectGroup` | Create, update, delete project folders |
| `POST` | `/batch/tag` | Create and update tags |
| `PUT` | `/tag/rename` | Rename a tag |
| `PUT` | `/tag/merge` | Merge one tag into another |
| `DELETE` | `/tag?name=...` | Delete a tag |
| `POST` | `/column` | Create a kanban column; experimental |
| `POST` | `/project/{projectId}/task/{taskId}/comment` | Create task comment |
| `PUT` | `/project/{projectId}/task/{taskId}/comment/{commentId}` | Update task comment |
| `DELETE` | `/project/{projectId}/task/{taskId}/comment/{commentId}` | Delete task comment |
| `POST` | `/api/v1/attachment/upload/comment/{projectId}/{taskId}` | Upload a comment attachment with multipart field `file` |

Task operation shapes:

```json
{"add":[{"id":"...","projectId":"...","title":"..."}]}
{"update":[{"id":"...","projectId":"...","title":"..."}]}
{"update":[{"id":"...","projectId":"...","status":2}]}
{"delete":[{"taskId":"...","projectId":"..."}]}
```

Task create/update exposes the observed Web API fields `content`, `desc`, `isAllDay`, `startDate`, `dueDate`, `timeZone`, `reminders`, `repeat`, `repeatFrom`, `repeatFlag`, `repeatTaskId`, `exDate`, `priority`, `columnId`, `tags`, `items`, and `isFloating`.

Recurring single-occurrence rescheduling (`dida task update <id> --project <p> --occurrence <time> --start <time> [--due <time>]`) reads the full task from `GET /batch/check/0` and submits a single atomic `POST /batch/task` containing both `update` (the preserved full series object with either an appended `YYYYMMDD` `exDate` for future occurrences or an advanced `startDate`/`dueDate` for the current head occurrence, plus decremented `COUNT` when present) and `add` (a detached non-recurring task linked via `repeatTaskId`). See [research/webapi-recurring-single-occurrence.md](research/webapi-recurring-single-occurrence.md).

`POST /batch/task` `update` overwrites omitted date/recurrence fields (`startDate`, `dueDate`, `repeatFlag`) on the server; when updating a scheduled or recurring task as a whole, read it first and include fields you intend to keep.

`priority` is represented internally as an optional field so `--priority 0` is sent explicitly and can clear an existing priority.

Incremental sync preserves `syncTaskBean.add`, `syncTaskBean.update`, `syncTaskBean.delete`, `syncOrderBean`, `syncTaskOrderBean`, and observed reminder delta containers in `sync checkpoint --json`.

Resource operation shapes:

```json
{"add":[{"id":"...","name":"...","viewMode":"list","kind":"TASK"}]}
{"update":[{"id":"...","name":"..."}]}
{"delete":["project-or-folder-id"]}
{"add":[{"name":"tag-name","color":"#147d4f"}]}
{"name":"old-tag","newName":"new-tag"}
{"from":"old-tag","to":"new-tag"}
{"projectId":"...","name":"Doing"}
```

Comment operation shape:

```json
{"id":"...","createdTime":"YYYY-MM-DDTHH:mm:ss.000+0000","taskId":"...","projectId":"...","title":"comment text","userProfile":{"isMyself":true},"mentions":[],"isNew":true}
```

The webapp client generates `id`, `createdTime`, `taskId`, `projectId`, `userProfile`, empty `mentions`, and `isNew` before sending a create request.
DidaCLI also supports verified comment attachment creation:

```bash
dida comment create --project <real-project-id> --task <task-id> --text "See attachment" --file ./probe.png --dry-run --json
```

The CLI uploads each file to the v1 comment attachment endpoint with multipart
field `file`, then sends `attachments: [{"id":"<uploaded attachment id>"}]` in
the comment create body. Use the real project id from `dida agent context
--json`; the logical `inbox` alias is not accepted by the upload endpoint. The
CLI checks the Web API attachment quota endpoints before uploading.

Existing task attachments can be downloaded with:

```bash
dida attachment download --project <project-id> --task <task-id> --attachment <attachment-id> --output ./file.doc --json
```

This only downloads an attachment that is already associated with a task. It
does not create, upload, associate, preview, or delete task attachments.

Task relationship shapes:

```json
[{"taskId":"...","fromProjectId":"...","toProjectId":"..."}]
[{"taskId":"...","parentId":"...","projectId":"..."}]
```

Column update/delete/order command coverage is pending. The webapp bundle references `POST /batch/columnProject`; first-class commands need observed payload shapes and tests.

Trash pagination:

```text
GET /project/all/trash/page
GET /project/all/trash/page?from=<next>
```

The response contains `tasks` and `next`. Use `from=<next>` for pagination.
Do not send `type=task`; live probes showed it is not accepted by the current
private endpoint.

The webapp bundle references task activity detail reads through the legacy v1
client:

```text
GET /task/activity/{taskId}
GET /task/activity/{taskId}?skip=<n>
GET /task/activity/{taskId}?lastId=<id>
```

Direct live probes showed that v2-style `/api/v1/task/activity/{taskId}` is the
wrong route when sent through the v2 base. The legacy v1 path is routed, but
success response shape and pagination still need a Pro-entitled account or
successful browser trace.

Observed tag merge behavior: the endpoint can return success while the source tag remains listed. Treat merge and delete as separate operations.

## Compatibility Rules

- Normalize known fields and ignore unknown fields.
- Keep raw response access behind `raw get`.
- Do not commit full live payload dumps.
- Add tests for request shapes before adding new write commands.
- Prefer first-class resource commands over exposing arbitrary raw writes.
