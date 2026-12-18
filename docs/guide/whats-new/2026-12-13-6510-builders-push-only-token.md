---
week: 2026-12-07
kind: Mergepace now
---
- **The access Mergepace gives a builder can only push, never open a pull request.** A builder run's token now covers pushing branches and nothing more, and the run no longer gets `GH_TOKEN`. The builder hands its pushed branch back, and with `handoff.open_pull_request` on, Mergepace opens the pull request itself. See [the command line](../reference/command-line.md#work).
