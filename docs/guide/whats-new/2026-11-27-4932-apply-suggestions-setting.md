---
week: 2026-11-23
kind: You can now
---
- **Choose whether Mergepace may act on its own suggestions.** The new `suggestions.apply` setting is `auto` by default, or `ask` to have a person decide every suggestion. Set it in the server's `.mergepace.yml` (and lock it there), or for an organization, project or repository with the settings API. Mergepace doesn't act on suggestions yet: when it does, it will only add a busy file to "One pull request at a time" or hand a task others wait on out first, never anything looser. See [suggestions Mergepace makes for you](../../stats.md#suggestions-mergepace-makes-for-you).
