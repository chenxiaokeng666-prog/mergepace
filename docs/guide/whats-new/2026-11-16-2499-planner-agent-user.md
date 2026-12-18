---
week: 2026-11-16
kind: Mergepace now
---
- **Runs planner agents as their own user.** With separate agent users, `sudo mergepace setup --agent-user` now also makes `<name>-planner`, so a planner never runs as the builder's user, and the worker checks it can't open the planner's key either. On a machine set up before, once it has a planner key, the worker stops before any agent runs and says to run `sudo mergepace setup --agent-user <name>` again.
