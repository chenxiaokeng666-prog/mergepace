---
week: 2026-11-16
kind: Mergepace now
---
- **A pull request waiting for a second reviewer says so.** When a merge rule asks for 2 reviewer agents and the reviewer Mergepace started has already approved, Mergepace can't start another one (it would count as the same reviewer). The agent plan used to say "nothing waits for a review" then. It now says "PR #N needs a second reviewer: connect another reviewer, or a person approves it", and so does the reason Mergepace gives for starting no more agents. Stuck now no longer tells you to start the reviewer for it.
