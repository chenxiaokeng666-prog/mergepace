---
week: 2026-11-16
kind: Mergepace now
---
- **Reviewers start within a minute or two of CI passing.** Mergepace used to wait for its next regular round before starting a reviewer agent, which could be 10 to 20 minutes after the checks went green. It now starts one as soon as the merge rules check says a reviewer agent is next.
