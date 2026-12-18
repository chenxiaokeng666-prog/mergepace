---
week: 2026-11-23
kind: You can now
---
- **Say which repository files are required, recommended or off.** The new `repo_files` setting takes `required`, `recommended` or `off` for each kind of file a repository should have (`AGENTS.md`, `CONTRIBUTING.md`, `SECURITY.md` and the rest). It works at the server, organization, project and repository levels: the nearest level wins for each kind, and a level above can lock it or let levels below only tighten it. Every kind is `recommended` unless you say otherwise. Moving a kind back (for example `required` to `recommended`) is listed under "Looser:" before you save. Nothing checks your repositories for these files yet.
