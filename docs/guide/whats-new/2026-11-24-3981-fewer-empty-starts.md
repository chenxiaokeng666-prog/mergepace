---
week: 2026-11-23
kind: Mergepace now
---
- Starts fewer builders that find nothing to do: free tasks that change the same files are counted as one, since they can only be worked on one at a time. The count is also kept per kind of agent, so a builder isn't started for work only another kind can take.
