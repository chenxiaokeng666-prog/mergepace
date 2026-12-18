---
week: 2026-12-14
kind: Mergepace now
---
- **`mergepace work` checks that its agent can call Mergepace's tools.** Before it takes work, and then once a day, the worker asks the agent to call a read-only Mergepace tool. If the agent is refused (a tool that isn't allowed, an untrusted folder), the worker takes no work and prints what to allow, for example `mcp__claude_ai_mergepace` in the agent's allowed tools, instead of paying for starts that can't do anything. A run that ends with a refused Mergepace tool also blocks new work until the check passes, and its task goes back without counting as a try.
