---
week: 2026-11-16
kind: Mergepace now
---
- **Seals task webhook secrets with your organization's key.** On the hosted app, each repository's task webhook secret is now sealed with your organization's own key, not the server's, and it is deleted with your organization's data. Deleting the organization's data also makes its task webhooks answer 404, as if there were no secret.
