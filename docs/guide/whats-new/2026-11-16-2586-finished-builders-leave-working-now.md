---
week: 2026-11-16
kind: Mergepace now
---
- **Drops finished builders from Working now sooner.** A builder Mergepace started that holds no task and hasn't called in for 5 minutes no longer counts as working: it gave its task back and stopped, or never took one. Before, it stayed for 10 minutes, so the agent count could read over the target, and the next builder for a free task waited. A builder holding a task counts as long as it holds it, as before.
