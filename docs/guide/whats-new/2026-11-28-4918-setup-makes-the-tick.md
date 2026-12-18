---
week: 2026-11-23
kind: You can now
---
- **Set up pay-per-request hosting on Cloud Run in one step.** Run the setup script once with `CLOUD_RUN_BILLING=request` in front: it sets the background mode, makes the tick's secret and a Cloud Scheduler job that calls the tick every minute, and later runs keep it without being told again. Any other scheduler (cron, a scheduled CI workflow) can call the tick instead. The hosting guide now also says when paying only while requests run is cheaper; see [Pay only while requests run](../../hosting.md#pay-only-while-requests-run).
