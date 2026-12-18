---
week: 2026-12-07
kind: Mergepace now
---
- **Builders on your own computers hand their work back without extra setup.** A run with Mergepace's push-only GitHub access is told to give its claim back with the `mergepace` command, which uses the run's own key: `mergepace release --lease <claim> --pushed-branch <branch>` (also `--question` and `--after`). Claude Code runs don't get Mergepace connector tools, which sign in as you. And when a run ends still holding its claim, Mergepace looks for the branch it pushed during that claim and keeps it with the task, so the next builder (or Mergepace itself, with `handoff.open_pull_request` on) finishes it instead of the work being lost. See [the command line](../reference/command-line.md).
