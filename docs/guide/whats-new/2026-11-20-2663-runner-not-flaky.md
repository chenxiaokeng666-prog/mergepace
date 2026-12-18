---
week: 2026-11-16
kind: Mergepace now
---
- **A lost runner or a cancelled run is no longer counted as a flaky test.** When a CI job failed only because its runner stopped or its run was cancelled, and then passed on the same commit, Mergepace records nothing as flaky. Stuck now no longer asks you to fix a test that never failed, and the Report's Flaky tests count only failures that weren't the runner's.
