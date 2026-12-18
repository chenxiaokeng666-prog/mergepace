---
week: 2026-11-16
kind: Mergepace now
---
- **The Overview and Rules agree with the merge decision on risky files.** Where nobody else can approve and your repository uses Mergepace's built-in rules, a pull request that changes risky files shows as waiting for a reviewer agent, with "Risky files need a reviewer agent here, because nobody else can approve.", instead of needing 1 person or showing as stuck. Rules › **What this means for your open pull requests** says the same.
- **Restore only shows when it can work.** In Rules › **Recent changes**, a change whose earlier value a lock from above won't allow has no **Restore**, so pressing it never fails on save.
- **The Report's tile is called "main was red".** It counts all the time main was red, from any workflow, which is a different number from "Tests failing on main".
