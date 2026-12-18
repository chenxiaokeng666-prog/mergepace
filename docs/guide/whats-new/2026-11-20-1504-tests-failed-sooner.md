---
week: 2026-11-16
kind: Mergepace now
---
- **"Tests failed" arrives sooner.** Mergepace no longer waits the full 2 minutes before telling you tests failed: it sends the message as soon as it has checked that commit's tests. A commit whose tests never got a runner still gets "CI didn't run", not "Tests failed".
