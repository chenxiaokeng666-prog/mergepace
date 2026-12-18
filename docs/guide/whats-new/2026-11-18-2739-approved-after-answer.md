---
week: 2026-11-16
kind: Mergepace now
---
- **No wasted reviewer after a person's review.** When a builder answers a request for changes and the commit is then approved, Mergepace starts a reviewer to post the Approve line only if the request was made as a comment. If a person asked in a review, only their newer review lifts it, so Mergepace starts nothing and Stuck now tells you to ask them to look again. Under a rule that needs two reviewer agents, it no longer starts a reviewer that would count as the same one. And while a builder's answer waits for a second review, Stuck now says so instead of "Start a builder".
