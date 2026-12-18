---
week: 2026-12-07
kind: Mergepace now
---
- **No builder is started for a failure that isn't the pull request's.** When every failed test also fails on main, fails on three or more other pull requests, is on the known-flaky list, or CI never finished, Mergepace holds the pull request and says why in plain words (for example "Fails because main is broken: waits for the fix"). If Mergepace can't tell, a builder starts as before. Nothing to set up.
