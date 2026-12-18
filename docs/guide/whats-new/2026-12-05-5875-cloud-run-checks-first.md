---
week: 2026-11-30
kind: Mergepace now
---
- **The Cloud Run script checks first, before it saves anything.** When Cloud Run can't pull the worker image (it pulls only from Artifact Registry and Docker Hub), the script stops and gives the lines that copy the image to Artifact Registry, then `IMAGE=<copy> bash cloud-run.sh`. When gcloud has no worker pools, it says to run `gcloud components install beta`. And a new worker account that Google Cloud doesn't know yet is tried again for a few seconds instead of stopping the script. See [The worker in a container](../../worker-container.md#run-it-on-cloud-run).
