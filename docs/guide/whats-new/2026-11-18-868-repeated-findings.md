---
week: 2026-11-16
kind: Mergepace now
---
- **Suggests a new rule when reviewers keep asking for the same fix.** When blocking review findings name files of one kind in one folder (for example `internal/web/*.go`) in 3 or more reviews in 14 days, the Report's "What to change" says "Reviewers asked for the same fix 4 times: add a line to AGENTS.md (or Rules for agents)." With the planner set to Everything, its next run reads those reviews and opens one `idea` issue with the line it proposes. The suggestion never starts a planner on its own.
