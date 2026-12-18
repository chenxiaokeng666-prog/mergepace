---
week: 2026-11-30
kind: You can now
---
- **Give your worker the agent's API key instead of signing the agent in.** Start the worker with the agent's API key in its environment (for Claude Code, `ANTHROPIC_API_KEY`; `mergepace work --print` names the variable) and its slots are ready without anyone signing in, with separate agent users too. The key goes to the agent only: it's never printed, logged or sent to Mergepace.
