---
week: 2026-11-16
kind: Mergepace now
---
- **The digest says when the newest can't be loaded.** If the newest digest doesn't come (an error, or no answer within a minute), the page says "Couldn't load the newest digest. Reload in a minute." instead of "Loading…" forever, and keeps the last digest it had. A digest with parts Mergepace couldn't read no longer replaces a complete one, so the next visit opens with the complete one.
