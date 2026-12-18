---
week: 2026-12-07
kind: Mergepace now
---
- **A builder on your own computer gets its GitHub access from Mergepace.** When Mergepace runs as a GitHub App, `mergepace work` no longer needs a token, `gh` or a git sign-in on the computer: each builder run gets access to its one repository that can only push branches, git gets a fresh token whenever it needs one, and nothing is saved on the computer. The builder hands its pushed branch back, and with `handoff.open_pull_request` on, Mergepace opens the pull request itself. Before a builder waits for work, it also checks it can reach each repository, and says what to fix for any it can't, instead of taking tasks there it can't finish. See [the command line](../reference/command-line.md#work).
