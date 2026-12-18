---
week: 2026-11-30
kind: You can now
---
- **Have an agent try your app after each deploy.** Set `qa: after_deploy` (or `daily`) and Mergepace starts a QA tester agent that uses your app like a person would and files the bugs it finds, with the steps, what it expected and what it saw. It needs the app's address: `qa_url`, or the address of your deploys when Mergepace knows it; Team says "Add the app's address" until there is one. It runs one at a time, never while agents are paused, and Mergepace never opens your app or keeps a login for it. See [the QA guide](../../qa.md).
