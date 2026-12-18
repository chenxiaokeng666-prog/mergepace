---
week: 2026-11-16
kind: Mergepace now
---
- **Says why a renamed repository's task webhook stops.** After you rename a repository or move it to another owner, its task webhook's old secret no longer works. The webhook's new address now answers that you need a new secret, instead of answering as if there were no webhook, and the old secret is no longer kept under the old name. Make a new secret in Rules, under Where tasks come from, and sign with it.
