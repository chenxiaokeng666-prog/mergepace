---
week: 2026-12-07
kind: Mergepace now
---
- **Stuck now says why a pull request with failing CI is left alone.** When its failure isn't its own (main is broken, other pull requests fail the same way, a known flaky test, or CI never finished), Today and `repo_status` list it with the reason in plain words and one next action: wait for the fix, or re-run the checks. Nothing to set up.
