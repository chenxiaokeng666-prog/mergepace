---
week: 2026-11-16
kind: Mergepace now
---
- **A failing or conflicted agent pull request gets a fixer again once the files it needs are free.** If the first fixers stopped because another pull request held those files, they no longer use up the tries: when the other pull request merges or closes, Mergepace starts a fixer again.
