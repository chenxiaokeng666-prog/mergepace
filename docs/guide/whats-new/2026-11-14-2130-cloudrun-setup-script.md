---
week: 2026-11-09
kind: Mergepace now
---
- **The Cloud Run setup script takes support addresses in any case, and does less work on a re-run.** `SUPPORT=` accepts `HTTPS://` or `MAILTO:` as well as lower case, and a bare email address. A run where nothing changed makes no new secret version and no new revision. Pass `LEGAL_DIR=github` to take the privacy and terms texts from GitHub's default branch, so you don't need a copy of the repository: `LEGAL_DIR=github bash setup.sh PROJECT_ID --pages`.
