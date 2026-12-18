---
week: 2026-11-16
kind: Mergepace now
---
- **Changing the rules never leaves an old "yes" behind.** When a change can change what may merge (merge rules, risky files, reviewers, a lock, a repository moved into or out of a project), the "Mergepace merge rules" check on each pull request that could merge turns to "In progress: The rules changed, checking again" (as soon as GitHub takes it), and every open pull request there is checked again with the new rules. This works whichever server posted the result, and after a restart.
