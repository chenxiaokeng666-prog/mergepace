---
week: 2026-11-16
kind: You can now
---
- **Change the server's token key without breaking anything.** Whoever runs the server can keep the old key as `MERGEPACE_TOKEN_KEY_OLD` next to the new `MERGEPACE_TOKEN_KEY`: Mergepace moves every saved secret onto the new key in the background, access keys and sign-ins made with the old one keep working meanwhile, and the log says `Rotation finished: remove MERGEPACE_TOKEN_KEY_OLD` when the old key can go. This works on a hosted server too. The steps, and those for changing the GitHub App's private key, are in [Hosting](../../hosting.md).
