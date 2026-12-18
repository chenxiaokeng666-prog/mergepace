---
week: 2026-11-16
kind: Mergepace now
---
- **Keeps a planner's sign-in in the worker container.** The worker image now makes the agent user `mpagent-planner` with its home in the volume, like `mpagent-builder` and `mpagent-reviewer`, so a container set up to plan keeps the planner agent's sign-in across restarts. Rebuild the image. A container that already plans keeps its old volume, which has no home for the planner: make it once with `docker exec -u root mergepace-worker install -d -o mpagent-planner -g mpagent-planner -m 700 /home/worker/agents/mpagent-planner` (see [The worker in a container](../../worker-container.md#restarts-and-updates)). Then sign the planner in once: `docker logs mergepace-worker` gives the line.
