---
week: 2026-11-16
kind: Mergepace now
---
- **"This week vs last week" no longer compares against a week that wasn't counted fully.** If a day lost events, or Mergepace started counting partway through a week, that week's numbers show "not counted fully" and the row shows no change, instead of a misleading figure like "6 merged last week, up 616". The Overview's "merges that broke the tests on main" shows "–" rather than 0 while nothing is stored for the week.
- **The Report's "Tests on main, day by day" now follows Mergepace's own numbers**, so a day shows red when the rest of the Report says main's tests failed that day. Days from before Mergepace started counting still come from GitHub's test runs.
