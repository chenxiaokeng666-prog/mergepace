---
week: 2026-11-23
kind: Mergepace now
---
- **A document whose repository moved stops being sent.** Every time Mergepace reads a document in a repository (a `git` reference), it first checks that the repository still belongs to the organization it was added for, even if the move was never announced. If the repository moved, or Mergepace can't tell who owns it just then, agents stop getting the document. The **Rules for agents** list says "Can't send …" under its name, with what to do next. Once the repository is back where it was, the document is sent again.
