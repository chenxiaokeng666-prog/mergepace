---
week: 2026-11-23
kind: Mergepace now
---
- **Pull requests that change docs next to code wait for each other.** A pull request that changes only a Markdown file or image in a folder with other kinds of files now counts as changing that folder, so it and another pull request in the same folder no longer merge within one CI cycle of each other. Folders that hold only docs still count as no change.
