---
week: 2026-11-16
kind: Mergepace now
---
- **Two agent pull requests that change each other's files no longer wait on each other.** When both need an agent, the older one now gets one first and the newer one waits for it, so they no longer sit untouched while work on their files stays blocked.
