---
week: 2026-11-16
kind: Mergepace now
---
- **No builders for an empty pull request.** When an agent's pull request changes no files (its work already reached main another way), Mergepace stops starting builders to fix its CI or requested changes. Stuck now shows it as **no_changes**: close the pull request, or push again if it should add something. Mergepace never closes it for you.
