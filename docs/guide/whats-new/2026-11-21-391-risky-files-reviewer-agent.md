---
week: 2026-11-16
kind: Mergepace now
---
- **Risky files can merge when you're the only one who can approve.** With the default rules and nothing saved, changes to risky files and pull requests with a security alert open now need a reviewer agent while nobody besides whoever opened the pull request can approve, for example when your agents open pull requests under your own account. Once someone else can approve, they need 1 person again, as before. Rules you saved or wrote in `.mergepace.yml` don't change.
