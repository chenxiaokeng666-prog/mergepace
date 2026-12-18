---
week: 2026-11-16
kind: Mergepace now
---
- **Every task number on an `After:` line counts.** A line such as `After: #31 (holds a.go), #40` used to wait for #31 only, so the task could start before #40 was done. Now the task waits for both. Numbers inside brackets are still read as a remark, so `(see #12)` doesn't hold the task.
