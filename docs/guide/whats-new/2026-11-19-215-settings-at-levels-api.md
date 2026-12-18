---
week: 2026-11-16
kind: You can now
---
- **Read and change settings for an organization, a project or a repository over the API.** `GET /api/v1/settings?repo=owner/name` lists every setting in force for a repository and which level it comes from, which level locks it, and the stricter levels above it. `/api/v1/levels/settings/{setting}` reads, sets or removes one setting at one level, against the version you read, so nobody's change is overwritten. Changes come only from people signed in on the pages who may change that level, never from an agent's key. Merge rules looser than a stricter organization's or project's answers to the three questions are refused, with what is looser and what to choose instead. See [Agent tools and API](../reference/agent-tools-and-api.md#settings).
