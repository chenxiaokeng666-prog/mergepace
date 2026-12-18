---
week: 2026-11-16
kind: You can now
---
- **Send tasks to Mergepace from your own tracker or planner with a signed webhook.** `POST /api/v1/tasks/hook/<owner>/<name>` adds a task to the repository's list, or removes one with `{"remove": "<ref>"}`, without an access key: each request is signed with the repository's own secret and a timestamp, so a copied request can't be sent again. It answers only while the webhook is on for the repository. See [From a webhook](../../tasks.md#from-a-webhook).
