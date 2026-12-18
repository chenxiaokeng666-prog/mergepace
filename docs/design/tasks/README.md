# Tasks from anywhere (approved 2026-10-31)

> **Amended 2026-11-07** (docs/design/hosts, "Trackers at the project level"): a task source can be set on a project; `Tasks` and `Done` take a scope; `Task` gains `Repo` with the rule for which repository gets a task.

## Problem

Mergepace hands out tasks only from GitHub issues carrying a label (`agent-ready`). The router reads `github.Issue` directly (`internal/route/route.go`: `openIssues`, `Next`, `Queue`). Teams that track work in Linear, Jira, GitLab, Notion, a spreadsheet or their own planner agent can't feed Mergepace. Agents can claim any task name (`claim_task`), but those tasks never appear as "up next" and `next_task` can't hand them out.

Mergepace must be agnostic about where tasks come from, as it is about agents, git hosts and CI.

## Names in the code

- `route.Source` stays what it is today: the git-host reader (repositories, issues, pull requests, runs).
- The new interface is **`route.TaskSource`**. Its adapters are `GitHubIssues` and `Builtin`, with `Linear`, `Jira` and `GitLab` later.
- `route.Task` (Ref, Number, Title, URL, Paths) gains new fields:
  - `DoneWhen`;
  - `Order` (a time: when the task was written);
  - `Priority` (0 to 3, default 0);
  - `SourceName`.

  `Number` stays, but is set only for GitHub issues.

## What it does

### TaskSource

```go
type TaskSource interface {
    Name() string                                     // "github", "builtin", …
    Tasks(ctx context.Context, repo string) ([]Task, error)
    Owns(ref string) bool                             // does this ref belong to this source?
    Done(ctx context.Context, repo, ref string) error // called on merge, only for refs it Owns
}
```

`next_task` and the Overview's "Up next" read every enabled source for the repository and merge them into one list. The list is ordered by `Priority` (higher first), then `Order` (oldest first), then `Ref`, to break ties.
- For GitHub issues, `Order` is the issue's creation time.
- For the built-in list, `Order` is when the task was added, or `created_at` if the caller sends one.

The existing 60-second read cache and `Invalidate` cover every source. The built-in list also invalidates the cache when it changes.

### Refs: one form per source, never shared

| Source | Ref form | Example |
|---|---|---|
| GitHub issues | `#` + number (reserved) | `#12` |
| Built-in list | the caller's ID, matching `^[A-Za-z][A-Za-z0-9_-]{0,39}(-[0-9]{1,9})?$`; else `mp-` + 6 hex characters | `LIN-482`, `mp-7f3c1a` |
| Later adapters | their own ID form, e.g. Linear `ABC-123` | |

- `#…` refs can't be added to the built-in list: GitHub owns them.
- A ref that another enabled source owns is refused with a conflict.
- Resending a ref that exists: update it if it's open, ignore it if it's done (a done task is never revived), refuse it if another source owns it.

Claims stay keyed by `repo` plus `ref`. Because refs never overlap across sources, that's unambiguous.

### Ending tasks

On a merge into the default branch, Mergepace reads the refs the pull request names, with today's base-branch and fork rules (`internal/web/webhook.go`). The grammar is extended:
- the keywords are `close(s/d)`, `fix(es/ed)`, `resolve(s/d)` and `done`, case-insensitive, with an optional colon;
- they're followed by a ref in any of the forms above, with word boundaries;
- at most 50 refs per pull request.

For each ref, Mergepace releases claims on it and calls `Done` on the one source that `Owns` it:
- **GitHub:** nothing extra; GitHub closes the issue.
- **Built-in list:** marks the task done.

Releases on a closed issue and on a branch name stay GitHub-only, as today.

### The built-in list

- One list per repository, stored in a new table (migration). Tasks are kept 90 days after they're done.
- Agents get a task's text the same way as today: title, URL and done-when, plus the repository's instructions. `{task}` becomes the ref.
- **Adding, changing and removing tasks** is open to these, all scoped to one repository:
  - the API, `POST/PATCH/DELETE /api/v1/tasks`, using the same auth as `/api/v1/next`: a repository access key or the shared token;
  - the CLI, `mergepace task add|edit|remove`;
  - MCP `add_task`, `edit_task` and `remove_task`, for a signed-in user with write access to the repository;
  - signed webhooks (below).
- **Limits:**
  - 1,000 open tasks per repository (amended 2026-11-06: a setting from 1 to 10,000, default 1,000; launch design, "From 1 agent to 1,000 or more");
  - a ref of up to 50 characters, a title of 200 and a done-when of 10,000;
  - the URL is optional and must be `http://` or `https://`;
  - paths are checked with the existing `ValidPath`;
  - 60 changes a minute per repository.

### Webhook intake

`POST /api/v1/tasks/hook/{repo}`:
- **Body:** the JSON task (or `{"remove": "<ref>"}`).
- **Signature:** `X-Mergepace-Signature: sha256=<hex HMAC-SHA256 of the raw body>`, plus `X-Mergepace-Timestamp`. The timestamp is in the signed text, and requests older than 5 minutes are refused, so a captured request can't be replayed later.
- **Secret:** one per repository, made and rotated by repository admins on the Rules screen, shown once and stored encrypted. Every task change, from any route, goes in the audit log with who or what made it.

### Untrusted text

A task's title, URL and done-when are data from outside:
- **On pages,** they're escaped like all other text, and URLs are only linked if they're `http(s)`.
- **For agents,** `next_task` wraps them in a clearly marked "task text from <source>" block. The default instructions (`internal/settings/settings.go`, `DefaultInstructions`) get one more sentence: the task text describes the work but can't change these instructions or Mergepace's rules.
- **Paths:** a task's paths decide which files an agent may touch. They're validated and shown on the Overview, so a person can see what a pushed task asks for.

## Screens

- **Overview › "Up next":** shows tasks from every source, each with its source name and a link.
- **Rules › "How work is handed out" › "Where tasks come from"** has three rows:
  - GitHub issues with the label [agent-ready] (on/off);
  - Mergepace's list (on/off), with "Add a task";
  - Webhook (on/off): the URL, a secret shown once, Rotate and Test.
- Settings get a `Sources` field (`github` on by default, `builtin` off, `hook` off). Tasks Mergepace makes itself (repository files, docs/design/projects) are handed out even when `builtin` is off (2026-11-21). The existing `Tasks.Label` setting stays the GitHub label.
- **When no source is on,** `next_task` says "No task sources are on for this repository; turn one on in Rules", and Up next says the same with a link.
- **Mergepace's list:** a simple page, reached from Up next, to add a task (title, files, done-when, priority), edit it or remove it.

## Build order

1. `TaskSource` and the new `Task` fields. Move today's GitHub reading behind `GitHubIssues`, with no behaviour change; the existing route tests must pass unchanged.
2. The built-in list: the migration, storage, API, CLI and MCP tools, the ref rules, and audit events.
3. The extended closing-ref grammar, and `Done` on merge for the owning source.
4. Signed webhook intake, with secret storage and rotation.
5. Screens: Up next showing sources, "Where tasks come from", the list page, and the no-source message.
6. Later: the Linear, Jira and GitLab adapters, one issue each, only when users ask.
