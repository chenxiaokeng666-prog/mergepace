---
week: 2026-11-23
kind: You can now
---
- **Make a project with its repositories in one step.** On an organization's Projects tab, **Make a project** now has a checklist of the organization's repositories, each with where it is now. Tick some and you get one preview of them all (the lines that get looser first), then **Make it**. A project's **Add repositories** does the same for a project that exists. **Move to** on each repository is still there for single moves. The API's `POST /api/v1/projects` takes an optional `repos` list, and the preview and move calls take several repositories too.
