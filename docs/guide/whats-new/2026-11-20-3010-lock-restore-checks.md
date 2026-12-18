---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now checks locks and restores more closely.** An organization's lock confirmation now lists every repository that sets its own value, including one in no project whose settings were only ever changed on its Settings page. A lock that copies a value from the level above is refused with a new confirmation if that value changed meanwhile. And "Restore the previous version" refuses merge rules that carry trusted reviewer accounts or the brake on merging, just as setting them does.
