---
week: 2026-12-07
kind: Mergepace now
---
- **The one-line machine setup downloads its build again.** On a server that limits how big one answer can be (such as Google Cloud Run), the download of the Mergepace program failed and the setup stopped with "couldn't download". Builds now stream, so they arrive in full. A build the server can't offer answers "no build for this machine; ask whoever runs this server to add it" instead of an empty error.
