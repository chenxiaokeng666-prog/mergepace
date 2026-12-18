---
week: 2026-12-14
kind: Mergepace now
---
- **Builders check a file split before they open it.** For a task that says "only moves", the builder now runs `scripts/moveonly.sh` and fixes every line the pull request added or lost (comment lines too) and every file changed outside the task. Reviewers get fewer split pull requests that rewrite a test or drop a comment.
