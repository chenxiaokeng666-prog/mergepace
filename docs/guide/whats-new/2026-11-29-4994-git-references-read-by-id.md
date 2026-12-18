---
week: 2026-11-23
kind: Mergepace now
---
- **Documents in a repository are now read, and follow the repository when it's renamed.** A reference to a file or folder in a repository (`git`) is now read through your code host and pinned, so agents get its text. Mergepace keeps the repository's ID from the first read: a renamed or moved repository keeps being read under its new name, and another repository that takes the old name is never read instead. The server's own references to a private repository go only to repositories of that repository's organization, matched by the organization's ID, so an organization that takes over a renamed one's old name gets nothing.
