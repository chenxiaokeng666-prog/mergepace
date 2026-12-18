---
week: 2026-11-16
kind: Mergepace now
---
- **Agents that use the HTTP API keep their repository's merge checks up to date while they work.** Before, only agents using the connector and visits to the repository's page counted, so a repository whose agents used the API could have its merge rules checked less often in the middle of their work. The "who starts next" preview also now counts a fix builder that couldn't start because a file was busy, as the starts themselves do.
