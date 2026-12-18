---
week: 2026-11-09
kind: Mergepace now
---
- **Refuses to start with a `MERGEPACE_WEBHOOK_SECRET` shorter than 32 characters**, so a weak webhook secret can't slip through. Make one with `openssl rand -hex 32`.
