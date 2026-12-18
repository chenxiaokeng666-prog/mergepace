# Codex

Codex signs in to Mergepace itself, so you paste no key into Mergepace and
no address into Codex's settings beyond the one line below. Once it's set up,
Codex asks Mergepace for its tasks.

## Set it up

1. **Add Mergepace to Codex.** Run these in a terminal. The second one opens
   GitHub sign-in.

   ```sh
   codex mcp add mergepace --url https://app.mergepace.com/mcp
   codex mcp login mergepace
   ```

2. **Give it work.** Say: "Get your next task from Mergepace and do it."

## If it doesn't work

See [when an agent you connected can't reach Mergepace](README.md#when-an-agent-you-connected-cant-reach-mergepace).
Mergepace claims each task it hands Codex, so no other agent gets the same
issue ([how it counts](README.md#how-mergepace-counts-their-work)).
