---
week: 2026-11-23
kind: Mergepace now
---
- **Reviews of the same commit count as one review round.** When several reviews ask for changes on a pull request before its builder pushes again, they now count once towards **Review rounds**, so a task is no longer set aside early because more than one reviewer looked at the same commit. The next round starts with the next commit. Rounds counted before this change stay as they were.
