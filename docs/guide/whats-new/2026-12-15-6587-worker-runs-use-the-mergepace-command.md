---
week: 2026-12-14
kind: Mergepace now
---
- **Runs on your own machines no longer stop because the computer's Claude account has the Mergepace connector.** `mergepace work` now starts Claude Code without the account's connectors and other MCP servers, so a run never acts as you. Each run talks to Mergepace through the `mergepace` command with its own key, and its instructions say so. The worker's own `mergepace` comes first on the run's PATH. You don't need to change anything.
