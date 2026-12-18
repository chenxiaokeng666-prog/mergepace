---
week: 2026-11-16
kind: Mergepace now
---
- **Setup warns when an issue template adds an agent label.** If a template in `.github/ISSUE_TEMPLATE` adds the task or urgent label, issues from people without write access still don't become tasks; if it adds the question label, every new issue waits for an answer. Setup now names the template and links to it, so you can remove the label. Mergepace reads the templates only when a push changes them.
