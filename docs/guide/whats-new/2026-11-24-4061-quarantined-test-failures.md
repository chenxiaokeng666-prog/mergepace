---
week: 2026-11-23
kind: Mergepace now
---
- **A quarantined test's failure shows up on its flaky issue, and the issue is fixed first.** When a quarantined test fails on main, Mergepace now comments on its "Flaky test" issue with the commit and the run (once a day at most), and agents get open flaky issues of quarantined tests before other work, after urgent ones. Nothing to set up.
