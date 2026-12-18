---
week: 2026-12-07
kind: Mergepace now
---
- **Stuck says who pushes a fix to files agents never edit.** When a review asks for changes on a pull request that changes agent rules (such as `AGENTS.md`), `.mergepace.yml` or CI files, Stuck now names those files and says a person has to push the change, instead of "Start a builder", which could never happen. No builder is started for it. See [Troubleshooting](../troubleshooting.md#changes-in-files-agents-never-edit).
