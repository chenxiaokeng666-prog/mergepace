---
week: 2026-11-23
kind: Mergepace now
---
- **A flaky test doesn't stop your agents twice.** When a test fails on your default branch and then passes on a re-run of the same commit, Mergepace puts it on a quarantine list (at most 10 tests). While its "Flaky test" issue is open, a failure of only that test on main no longer counts main as broken, so new work goes on and no fixer starts. The test leaves the list when its issue closes. It needs the flaky test issues (`flaky: {issues: true}` in `.mergepace.yml`); see [CI](../../ci.md#quarantined-tests).
