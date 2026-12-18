---
week: 2026-11-30
kind: Mergepace now
---
- **A pull request that leaves the merge train gets an agent.** When a train leaves a pull request out because it failed alone ("failed in train: <check>"), Mergepace starts an agent to fix it right away instead of waiting until its own CI turns red, and tells it which check failed. When a pull request is left out because it conflicts with another one in the train, the agent starts once that conflict reaches the default branch, and is told which pull request it clashed with. The usual limits apply: one agent at a time per pull request, and none while someone holds its task. See [Merge queue](../../merge-queue.md#when-your-code-host-has-no-queue-mergepaces-merge-train).
