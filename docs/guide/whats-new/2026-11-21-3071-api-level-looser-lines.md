---
week: 2026-11-16
kind: Mergepace now
---
- **Setting changes through the API say what gets looser.** When a change through the settings API (setting a value, "Use the level above's value" or "Restore the previous version") makes anything looser, for example Watch only → Full, the answer lists its `Looser:` lines and the audit log keeps them, as the Rules page does. A change that makes nothing looser lists none.
