---
week: 2026-12-07
kind: Mergepace now
---
- **The builder fixing a red main can add a file another open pull request changes.** While main is red only the fix merges, so `add_files` now adds such a file to the fix-main claim instead of refusing it, and names that pull request under `shared_with`: it needs main merged in once the fix lands. A file another agent's claim holds is still refused; the builder gives its claim back, and Mergepace starts a fixer again as soon as that claim ends, so main never stays red with nobody able to finish the fix.
