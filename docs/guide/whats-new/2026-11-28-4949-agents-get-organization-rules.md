---
week: 2026-11-23
kind: Mergepace now
---
- **Agents get the organization's and project's rules.** Every agent is now told the rules for agents of the repository's organization and project, between the server's and the repository's own, with each task, merge check and approval; `rules_version` changes when any of them changes. On a public repository only people with write access, and their agents, get the organization's and project's rules. When some rules can't be read just then, the answer says which.
