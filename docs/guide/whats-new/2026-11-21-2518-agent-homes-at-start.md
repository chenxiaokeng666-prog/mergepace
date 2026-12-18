---
week: 2026-11-16
kind: Mergepace now
---
- **Makes missing agent homes when the worker container starts.** Upgrading the worker container no longer needs the `docker exec -u root … install -d …` step: when a newer image has an agent user your volume has no home for yet (such as `mpagent-planner`), the container makes the home itself and says so in `docker logs mergepace-worker`. Rebuild the image, then just sign the new agent in once: the next lines in the log give the command.
