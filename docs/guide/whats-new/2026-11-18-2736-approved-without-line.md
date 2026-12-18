---
week: 2026-11-16
kind: Mergepace now
---
- **A pull request approved without the Approve line no longer waits forever.** When a builder answers a request for changes without pushing, and a reviewer then approves through Mergepace but leaves out the `Review on <commit>: Approve` line, Mergepace starts one more reviewer to post that line. If it still isn't posted, Stuck now says the request for changes stays until someone posts that line, and that you can post it yourself or ask for changes again, instead of telling you to start a builder.
