---
week: 2026-11-30
kind: You can now
---
- **Run your worker on Google Cloud Run.** Start the worker container once on your own machine with the line from the Team tab, then run the script that comes with the image: it saves the worker's keys and your agent's API key in Secret Manager and runs the worker on Cloud Run, always on, with no machine of yours to keep running. Other container services work the same way: the container now fills a volume that starts empty, and takes its keys from a file in the service's secret store (`MERGEPACE_KEYS_FILE`) that only the worker can read. See [The worker in a container](../../worker-container.md#run-it-on-cloud-run).
