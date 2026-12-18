---
week: 2026-11-16
kind: Mergepace now
---
- **Merges that broke main are counted the same way everywhere.** What to change, Wasted work and the Overview's "This week" now give one count (merges followed by failing tests on main) and one time (how long main's tests failed after them, with time several merges share counted once). "This week" no longer shows 0 while main was failing; it says "merges broke the tests on main" with the time.
