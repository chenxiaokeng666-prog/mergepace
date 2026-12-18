---
week: 2026-11-09
kind: Mergepace now
---
- **Starts a fix for every request for changes that keeps a pull request from merging.** A request for changes made in a review now stands until that same reviewer approves (by review or by a `Review on <SHA>: Approve` comment): someone else's review or comment no longer lifts it. A request made as a `Review on <SHA>: Request changes` comment is lifted only by a newer verdict comment from someone with write access, never by a review. Before, Mergepace could stop sending a builder for a request that still kept the pull request from merging, and the pull request waited with nobody fixing it. Requests for changes from people outside the repository are checked after everyone else's, so many of them on one pull request no longer delay the checks on others; while some can't be checked yet, that pull request stays on hold.
