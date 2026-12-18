---
week: 2026-11-16
kind: Mergepace now
---
- **Treats `CLAUDE.local.md` and `.mcp.json` as risky files.** A pull request that changes an agent's personal rules (`CLAUDE.local.md`) or the MCP servers, and so the tools, an agent gets (`.mcp.json`), in any folder, now needs the approval your rules ask for risky files, under every ready-made set. Before, an agent could change them and merge under "Agents merge when tests pass" or "Small changes". See [Merge rules](../../merge-rules.md).
