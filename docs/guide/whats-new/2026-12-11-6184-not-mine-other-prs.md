---
week: 2026-12-07
kind: You can now
---
- **Choose how many pull requests make a CI failure "shared".** When a pull request fails only in tests that fail on other open pull requests too, Mergepace waits for the shared fix. By default 3 other pull requests count; set `ci: {not_mine_other_prs: 5}` in your `.mergepace.yml` to change it (from 2 to 20).
