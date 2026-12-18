---
week: 2026-12-07
kind: Mergepace now
---
- **The merge rules check reminds you of a missing test, doc or change note.** When a pull request changes code but no test file or no docs file, the check's summary says so, with what to do next. It only reminds: it never holds a merge. A line such as `Tests: none, wording only` in the pull request's description clears that reminder. The defaults work in any language; change which files count, add your change-note files (such as `CHANGELOG*`), or turn a line off with `pr_checklist`. See [the pull request checklist](../reference/merge-rules-in-detail.md#pull-request-checklist).
