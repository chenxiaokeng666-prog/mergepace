---
week: 2026-11-16
kind: Mergepace now
---
- **The merge check sweep follows agent calls and page visits too.** A repository counts as busy when an agent calls in or someone opens its page, not only when GitHub sends an event. After a week with no event, agent call or visit, the sweep stops for that repository even if pull requests are still open, and the next one starts it again.
