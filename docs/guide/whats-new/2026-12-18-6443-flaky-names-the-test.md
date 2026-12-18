---
week: 2026-12-14
kind: Mergepace now
---
- **Flaky tests name the test, not just the CI job.** When CI's check output doesn't say which test failed, Mergepace now reads the end of the failed job's log once and names the failing tests (Go, pytest and jest) with their file. The Report's "Flaky tests" and the suggested task say `TestName`, not "matched by job only". Nothing to set up.
