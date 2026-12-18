---
week: 2026-11-16
kind: You can now
---
- **Undo a project's delete.** For 30 days after a project is deleted, an organization admin can bring it back through the API: first ask for the preview (`POST /api/v1/projects/{id}/undo/preview`), which lists what gets looser first, then send its versions to `POST /api/v1/projects/{id}/undo`. The project comes back with its name, settings and locks, and its repositories move back into it, except those you've put in another project since: they stay where they are.
