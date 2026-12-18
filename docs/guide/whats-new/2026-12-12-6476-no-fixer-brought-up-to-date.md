---
week: 2026-12-07
kind: Mergepace now
---
- **Failing pull requests no fixer could help get a fresh run.** When every builder started for a failing pull request stopped without a fix, it used to wait for a person. Mergepace now merges the latest main into it once, so a flaky or slow-runner failure, or one a file clash blocked, gets another run and another builder.
