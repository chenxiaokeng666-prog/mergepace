---
week: 2026-11-16
kind: Mergepace now
---
- **A reviewer run that can't approve says why, before it reviews.** When a reviewer run gets no approval key and its account has claimed tasks in the repository, so its approval couldn't count, it now stops before reviewing and says on the pull request why it got no key (for example "GitHub's API limit"), so another reviewer takes it. The server log has the same reason for each such run.
