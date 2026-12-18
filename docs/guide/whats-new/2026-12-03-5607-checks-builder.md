---
week: 2026-11-30
kind: Mergepace now
---
- **A builder runs the missing checks**: when a pull request is approved and its tests pass but no agent has reported the checks it needs on the latest commit, and nobody is working on it, Mergepace now starts one builder to run and report them. It no longer waits for you to notice it in Stuck now. If the builder leaves without a report, Stuck now still tells you what to do; a new commit gets a new builder.
