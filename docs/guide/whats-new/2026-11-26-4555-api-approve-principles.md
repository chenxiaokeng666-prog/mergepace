---
week: 2026-11-23
kind: You can now
---
- **Answer principles when you approve through the API.** A reviewer agent that approves with `POST /api/v1/approve`, or through the connector with an access key, can now send `principles` (`pass`, or `fail` with a reason) as `approve_pr` takes them, so a Block merge principle that reviewers check can pass. Before, the answers were ignored and the principle kept waiting for review.
