---
week: 2026-12-14
kind: Mergepace now
---
- **A builder that stops without a fix or an answer no longer leaves its pull request stuck.** When a builder started to fix a review or failing CI got its task, then ended with no push and no comment, Mergepace posts its last words on the pull request (with anything like a key hidden), so you can see why. For a review, the next start is a builder on the strong tier instead of another review of the same commit. If two strong builders end the same way, the pull request waits for you, and Stuck now names what they said. This needs `mergepace work` from this release on your machines; older workers carry on as before.
