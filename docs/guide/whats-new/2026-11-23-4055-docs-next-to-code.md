---
week: 2026-11-23
kind: Mergepace now
---
- **A doc next to code counts as a change.** When your base branch moves, Mergepace now treats a Markdown file or image that sits in a folder with other kinds of files (a package that may embed it, such as a guide built into the app) as a change to that folder, so a pull request there waits for CI on the merged result. Folders that hold only docs still count as no change.
