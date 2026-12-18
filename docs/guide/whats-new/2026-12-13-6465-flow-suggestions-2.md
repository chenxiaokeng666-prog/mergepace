---
week: 2026-12-07
kind: Mergepace now
---
- **What to change can now name four slowdowns that come from how waits feed each other.** Pull requests that keep catching up with main and re-running the tests (try the merge train), pull requests queuing behind another one in the same folder (keep fewer tasks open per folder), merges that each run the tests on main or deploy on their own (cancel older main runs, space deploys), and an open pull request limit that stays full while tasks are ready (merge approved ones first, add a reviewer, or allow more). Each shows its numbers and one place to change it. See [the Report in detail](../reference/report-in-detail.md).
