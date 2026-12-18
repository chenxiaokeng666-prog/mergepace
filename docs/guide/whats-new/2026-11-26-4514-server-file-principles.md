---
week: 2026-11-23
kind: You can now
---
- **Write principles in the server's own file.** Rules for agents in `agent_rules` can now be principles (`checked_by`, `when_fails`, `check` and the rest), as [Rules for agents](../../agent-rules.md) already said. Give each one an `id` like `p1`: repositories see it as a read-only principle from the server. A principle without an id, or with a repeated one, stops the server at start and says what to write. See the [settings file guide](../reference/settings-file.md).
