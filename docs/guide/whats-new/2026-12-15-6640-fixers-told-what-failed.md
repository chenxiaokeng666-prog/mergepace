---
week: 2026-12-14
kind: Mergepace now
---
- **A builder started to fix failing CI is told which jobs and tests failed.** Its start text lists them ("Failing: `web-mobile` (catalogue.test.ts …), `go-tests (1)`"), so it starts from the failure instead of guessing: a builder's git access can only push, so it can't read your CI's logs itself. The same goes for the builder that fixes a broken main.
