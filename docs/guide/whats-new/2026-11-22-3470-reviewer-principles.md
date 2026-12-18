---
week: 2026-11-16
kind: You can now
---
- **Have reviewers check your principles.** A principle the reviewer checks now shows on the merge rules check and in `can_merge`, one line each. The reviewer answers it in its verdict comment ("Principle repo:p2: Pass" or "Principle repo:p2: Fail: <reason>"). A failing **Block merge** principle, or one still waiting for a review, keeps that commit from merging; a **Warn** one only shows. `can_merge` now applies every principle the same way the check does.
