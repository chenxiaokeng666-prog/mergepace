---
week: 2026-11-23
kind: Mergepace now
---
- **Agents read the documents your rules point to.** `next_task`, `claim_task` and `can_merge` now list the references in force, and agents read the pinned version with the new `get_reference` tool (or `GET /api/v1/references/{id}`), even when they can't reach the document themselves. Only people with write access and their agents get them, and a private document is never sent for a public repository. See [rules for agents](../../agent-rules.md#references-documents-your-rules-point-to).
