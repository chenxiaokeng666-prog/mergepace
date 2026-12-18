---
week: 2026-11-09
kind: Mergepace now
---
- **Waits for CI that could fix a broken main before starting a fixer**: Mergepace waits for a re-run of main's failed CI, or for a newer commit's tests, before starting a fixer. After two hours of queued or running CI, it starts the fixer anyway. See [How to handle tests failing on main](../how-to/fix-main-when-tests-fail.md).
