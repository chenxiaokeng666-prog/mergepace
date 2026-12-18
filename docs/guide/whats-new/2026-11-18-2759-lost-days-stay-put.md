---
week: 2026-11-16
kind: Mergepace now
---
- **"Some events were lost" no longer moves to a new day.** When Mergepace missed a pull request closing, it marked that day as possibly incomplete, but later activity on the same pull request could move the mark to the day of the next refresh, so a new day was flagged again and again. The mark now stays on the day Mergepace first noticed.
