---
week: 2026-11-30
kind: Mergepace now
---
- **The organizations API finds an organization before it links a code account.** `GET /api/v1/orgs` lists, and `GET /api/v1/orgs/{slug}` answers, an organization made in Mergepace that has no code account linked yet, for the people it opens for on its page, with an empty list of code accounts. Anyone else still gets not found.
