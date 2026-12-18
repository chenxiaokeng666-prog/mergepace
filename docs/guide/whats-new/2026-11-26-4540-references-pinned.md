---
week: 2026-11-23
kind: You can now
---
- **List the documents your rules point to.** Whoever runs Mergepace can add up to 10 references under `agent_references` in the server's `.mergepace.yml`: a source such as `web` or `git`, the document's address and a title. Mergepace reads each one, pins the version it read and keeps it in its database, so a restart reads nothing again. A newer version is held, not used, until a person accepts it, and a document that can't be read keeps its last pin. See [Rules for agents › References](../../agent-rules.md#references-documents-your-rules-point-to).
