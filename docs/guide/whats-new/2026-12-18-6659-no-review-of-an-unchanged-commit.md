---
week: 2026-12-14
kind: Mergepace now
---
- **A pull request whose fixers pushed nothing waits for you at once.** When the 2 builders started for a review's requested changes stop without pushing a fix or answering the review in a comment, Mergepace no longer starts reviewers on the same, unchanged commit, which could only find no answer again. The pull request is held for a person right away, with a line saying why each builder stopped, and it no longer takes a place under the open pull request limit. A real comment from a builder still gets one second review.
