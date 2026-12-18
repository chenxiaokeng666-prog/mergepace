---
week: 2026-12-14
kind: Mergepace now
---
- **A builder started to fix failing CI gets the end of each failing job's log.** Mergepace reads the last 60 lines of up to 3 failing jobs once for each commit, with secrets hidden, and hands them to the builder, so it sees the error instead of guessing: its git access can only push, so it can't open your CI's logs itself. A second builder on the same commit gets the same lines without another read. The start text now also names the failing jobs and tests every time, not only when a flaky test was known.
