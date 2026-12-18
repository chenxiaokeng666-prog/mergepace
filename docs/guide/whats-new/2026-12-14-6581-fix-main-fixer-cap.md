---
week: 2026-12-14
kind: Mergepace now
---
- **A broken main no longer gets a new fixer every few minutes when none of them ever call in.** After two fixers for the same failing commit end without claiming the fix, Mergepace starts no more for that commit. It says to check the agent behind the launcher, or to fix main yourself. A new commit on main starts fresh.
