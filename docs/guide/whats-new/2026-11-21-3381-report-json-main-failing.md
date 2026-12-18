---
week: 2026-11-16
kind: You can now
---
- **Find the page's "main's tests failed" in the downloaded report.** `report.json` now has `default_branch_failing_hours`: how long main's tests failed from the merge that broke them to the next passing run, the same measure the screens show. `red_default_branch_hours` stays as it was: all the time main was red, merge or not. `mergepace replay` says the first, then the second.
