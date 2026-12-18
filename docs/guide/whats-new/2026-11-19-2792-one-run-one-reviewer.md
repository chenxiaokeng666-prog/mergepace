---
week: 2026-11-16
kind: Mergepace now
---
- **Counts one agent run as one reviewer, whatever names or access keys it uses.** A run Mergepace started that approves a pull request under two names (such as `reviewer-s-1111aaaa` and `reviewer-2-s-1111aaaa`) now counts once, even through two access keys. A rule that needs two reviewer agents, such as one for risky files, needs a second run or a person. The second approval is answered "same reviewer", naming the run's start, and says what to do next.
