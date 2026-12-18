---
week: 2026-11-09
kind: Mergepace now
---
- **Gives each reviewer run its own approval key**: when one scheduled task runs your builders and reviewers on the same account (its launcher runs as that account), each reviewer run gets a short-lived key from Mergepace when it asks `start_info`, and its approvals count with it. Only that account gets the key, it works only through the connector and only for that run, it ends with the run, and it is never shown again; with **Only another person** on, it counts as the person who added the launcher. For now, Mergepace still asks for a reviewer key from the Agents tab before it starts reviewers on such a setup; that step goes away in a coming update.
