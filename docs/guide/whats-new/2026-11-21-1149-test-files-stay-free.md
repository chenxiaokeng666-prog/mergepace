---
week: 2026-11-16
kind: Mergepace now
---
- **A task's Go file keeps its test file free for that task.** When a task's Paths name a Go file such as `internal/web/repo.go`, no other agent can claim `internal/web/repo_test.go` while the task is in progress or its pull request is open, so the builder doesn't find its tests taken. List the test file in Paths too if the pull request changes it: the merge rules still count it as outside the task's Paths otherwise.
