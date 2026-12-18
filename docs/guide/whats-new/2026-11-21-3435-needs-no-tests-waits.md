---
week: 2026-11-16
kind: Mergepace now
---
- **Waits 15 minutes before "Needs no tests" lets a pull request through.** A pull request whose files are all in `merge.needs_no_tests` folders now counts as passing tests only when no check has started in the 15 minutes since its last push. Before then it waits for tests, so a pull request can no longer be merged in the moment after a push, before its CI starts.
