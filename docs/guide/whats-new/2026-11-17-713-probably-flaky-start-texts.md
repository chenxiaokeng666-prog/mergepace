---
week: 2026-11-16
kind: Mergepace now
---
- **Agents are told when a failing test is probably flaky.** When a pull request's checks fail only in tests that failed and then passed on one commit of the main branch in the last 7 days, the agent Mergepace starts to fix it is told so: run the test again, or make it reliable, and leave the pull request's code alone. When main itself is broken in a test that was flaky before, the agent that fixes main is told to make that test reliable, not just retry it. Where the checks name no tests, the match is by job only, and the text says so.
