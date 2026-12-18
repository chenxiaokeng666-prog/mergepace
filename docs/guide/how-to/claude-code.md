# How to connect a Claude Code scheduled task

One Claude Code scheduled task (a routine on claude.ai) can serve every
role: Mergepace starts it when there is work and tells each run what to do.
You need to be an admin of the repository, signed in with GitHub.

On the repository's **Team** page, press **Add an agent**. The steps are
numbered; do them in order. They open right under the card at the top, with
**Claude Code in the cloud** picked.

1. **The Mergepace connector.** Add the address shown on claude.ai once
   (Settings, then Connectors). Skip this if you did it for another
   repository.
2. **Make one routine on claude.ai.** Press **Copy the prompt**, then
   **Open claude.ai routines**. Make a new routine, paste the prompt, pick
   this repository, set the trigger to **API** and press **Generate token**.
   It needs no schedule: Mergepace starts it.
3. **Paste its Fire URL and token.** Claude shows both; the token is shown
   only once. Paste them in the two fields (each name sits above its field). You don't type who it runs as,
   which roles it starts or (unless you want another size) the task size:
   they are filled in and shown.
4. **Save and test.** Mergepace tests the task once. Its row under **Your
   agents** shows **Testing…**, then **Connected**, or one of two results
(only one of these shows at a time):
   "Test failed: Claude Code refused the Fire URL or token" (copy both
   again and save again) or "No call-back after 5 min: check the prompt and
   the connector" (check that the routine's prompt is the one you copied
   and that the connector is added).

The roles come from **Who works here**, and the task runs as you (your GitHub
login), so there is nothing else to type. Mergepace keeps the token
encrypted and never shows it again, in a page, a log or an export.

If the page says the Fire URL can't be used, copy it again from the task's
API trigger: it starts with
`https://api.anthropic.com/v1/claude_code/routines/` and ends with `/fire`.

If the token leaks, open the task on claude.ai, press **Edit** and
**Regenerate** the token: the old one stops working at once. Then remove the
launcher on the **Team** page and connect the task again with the new
token.

People with write or read-only access see the line and "Ask an admin of
this repository to connect it". On a server without sign-in with GitHub,
whoever runs it adds the task for you (the launcher API, in the server's
docs: docs/launchers/claude-code.md).
