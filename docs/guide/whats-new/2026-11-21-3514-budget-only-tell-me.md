---
week: 2026-11-16
kind: You can now
---
- **Set a usage budget to only tell you when it is reached.** A usage budget used to hold new agent starts and tasks as soon as it was full. Now a budget can have `reached: notify` in the settings API: agents keep being started and handed tasks. Leaving it out, or any value Mergepace can't read, still holds. Choosing "only tell me" counts as looser, so it asks first with a **Looser:** card, and a level above can lock it. The budget form will offer the choice soon.
