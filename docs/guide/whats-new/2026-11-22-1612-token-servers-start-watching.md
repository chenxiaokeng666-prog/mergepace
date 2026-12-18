---
week: 2026-11-16
kind: Mergepace now
---
- **A new repository starts in Watch only on a server with a GitHub token too.** Until now only a GitHub App install did that; with a token, the first webhook or agent call for a repository Mergepace had never seen started it on Small but in Full, so agents were handed work at once. It now starts in Watch only as well: agents are told to wait until you pick **Turn on** on the Overview. Repositories that already have settings or history keep what they have.
