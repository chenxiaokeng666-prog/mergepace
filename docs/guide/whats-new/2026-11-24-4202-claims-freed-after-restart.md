---
week: 2026-11-23
kind: Mergepace now
---
- **Files are free sooner after a restart.** If a pull request merged while Mergepace was restarting or being updated, its agent's claim is now released at the first read of the open pull requests, instead of holding its files until it expires (2 hours by default). If it was closed without merging, its agent is told to stop, as after a normal close.
