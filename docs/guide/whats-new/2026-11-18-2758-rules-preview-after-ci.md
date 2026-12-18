---
week: 2026-11-16
kind: Mergepace now
---
- **The Rules page no longer shows "Tests not passing" after CI passed.** In "What this means for your open pull requests", a pull request could keep showing old test results when tests finished while Mergepace was still checking it. Mergepace now throws that check away and reads again, so the preview matches what happened.
