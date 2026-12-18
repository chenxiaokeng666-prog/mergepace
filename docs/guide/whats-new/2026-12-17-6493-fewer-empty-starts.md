---
week: 2026-12-14
kind: Mergepace now
---
- **No agent is started to fix a pull request while it would be told to wait.** When enough agents are already working for the pace target, Mergepace used to start a fixer for review changes, failing CI or a conflict anyway, and its first call was refused: a paid run that did nothing. Now the fix waits, and the Team page says so, until an agent finishes.
