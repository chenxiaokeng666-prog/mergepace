---
week: 2026-11-16
kind: Mergepace now
---
- **Clearer command-line help and errors.** `mergepace login --help`, `setup --help` and `ci --help` print the help and finish normally (`ci --help` no longer starts a run). `mergepace login` to a server it can't reach names the address and what to check, with a link to the public Help. A missing `--pr` or `--lease` says what it is for and shows an example command. `mergepace smoke` on a draft pull request says "#N is a draft: mark it ready for review, or pick another pull request". The "fix main" task no longer asks agents to write "Fixes mergepace:fix-main"; only the branch it names counts.
