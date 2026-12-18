---
week: 2026-11-16
kind: Mergepace now
---
- **A second reviewer launcher counts as a second reviewer.** When a merge rule needs 2 reviewer agents (for example for risky files) and one reviewer launcher's run approved, Mergepace starts the next review through another reviewer launcher, the strong one first for a risky pull request, and never through the first one again. Each launcher's runs count as that launcher's one reviewer, so two launchers make two reviewers and the pull request can merge without a person. With one launcher, nothing changes.
