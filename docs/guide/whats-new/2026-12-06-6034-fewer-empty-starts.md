---
week: 2026-11-30
kind: Mergepace now
---
- **Fewer builder starts that find nothing to do.** When a builder was just started for a free task, the idle-team check could start one more for the same task, and it found none. Tasks held for a builder on its way are now left alone, so fewer runs start empty.
