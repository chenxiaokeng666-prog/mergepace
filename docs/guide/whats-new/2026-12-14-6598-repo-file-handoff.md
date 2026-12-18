---
week: 2026-12-14
kind: Mergepace now
---
- **A repository's own `.mergepace.yml` now turns on hand-off pull requests and lists agent accounts.** `handoff.open_pull_request: true` and `agents.authors` in the file on the default branch used to be ignored, so a builder's pushed branch waited for a person to open its pull request. Mergepace now reads both (re-read after each push to the default branch). The file can only turn hand-off on and add accounts; a setting made on the website stays.
