---
week: 2026-11-16
kind: Mergepace now
---
- **Keeps each integration inside what you allowed.** Every call an integration makes is checked against the scope you saved (its projects, teams or spaces) and refused before it's sent when it reaches anything else. What it reads goes only to the repository you picked under "may serve", never to a public one. Each call, refused ones included, is kept in a read and write log for 90 days. Once an integration is in use, changing or removing it needs admin access on GitHub, and "Revoke the secret" stops it at once and shows who did it and when.
