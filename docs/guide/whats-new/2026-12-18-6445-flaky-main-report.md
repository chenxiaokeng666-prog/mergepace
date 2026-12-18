---
week: 2026-12-14
kind: Mergepace now
---
- **A fix-main builder can now say "this is flaky" instead of stopping.** When the failing test on main passes every time it runs again, the builder reports it. Where you turned on `ci.rerun_failed_on_main`, Mergepace runs main's failed jobs again once; it files the flaky test's task where `flaky.issues` is on, and ends the builder's claim. If the second run fails too, the fix-main task comes back marked "Failed twice: not a flake". With the setting off, nothing is run again.
