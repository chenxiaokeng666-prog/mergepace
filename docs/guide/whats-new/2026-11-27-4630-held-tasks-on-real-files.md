---
week: 2026-11-23
kind: Mergepace now
---
- **Fewer tasks wait for your Allow.** With Improvement ideas at Agents decide, a task whose `Paths:` line is a pattern or a folder, such as `internal/sim/**`, is held for a person only when it reaches agent rules, `.mergepace.yml` or CI files that are in your repository now. A folder with none of them goes out as usual. A task that names one of these files itself is still held, and so is every pattern that could reach one while Mergepace can't read your files.
