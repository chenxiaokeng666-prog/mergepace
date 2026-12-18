---
week: 2026-11-16
kind: Mergepace now
---
- **`mergepace work` ends an agent that reached its run limit.** When a run goes past its most minutes or usage per run, the worker now ends the agent, gives its task back to the queue and says so once, instead of leaving it working on files another builder may take next.
