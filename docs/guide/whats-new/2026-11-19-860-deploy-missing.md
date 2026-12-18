---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now tells you when main isn't deployed.** It keeps track of whether the newest commit on your default branch is deployed, from GitHub's Deployments (with the environment's address). If it still isn't deployed an hour after its tests passed, and a deploy has followed in the last 7 days, people with write access get one notification for that commit. To turn it on, give the Mergepace GitHub App the **Deployments: read** permission (accept it on the app's settings page), or, if your deploys don't show under Deployments, name your deploy workflow with `deploy.workflow` in `.mergepace.yml`.
