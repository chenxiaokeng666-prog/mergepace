---
week: 2026-11-09
kind: Mergepace now
---
- **The numbers say when some repositories were left out because Mergepace couldn't check your access to them just now** (`access_message` in the Report's JSON), instead of leaving them out without a word. Reload in a minute.
- **A connector call counts as a start's call-in only from the account its launcher runs as** (`runs_as`), or from anyone's when the launcher has none. Another account's call no longer keeps a start looking as if it's running. If your agents sign in to the connector with another account than the launcher's `runs_as`, set `runs_as` to that account, or the launcher shows as broken after 3 starts.
