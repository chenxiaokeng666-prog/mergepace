# How to add a second agent

Mergepace hands each task to one agent at a time, so adding a second
agent doubles the work only when there is enough free work. Add one
agent, watch it for a day, then add another.

1. Open **Team** on the repository. If **What this repository needs**
   says a launcher is missing (such as "No strong builder launcher: add one
   on the Team page"), press **Add** next to it: it opens the routine, the recommended way. Or press
   **Add an agent**, the blue button in the card at the top of the page. It
   opens the steps right under that card. They are open already until the
   first agent has asked for work; after that they stay folded, so the page
   stays short.
2. Pick how it starts from the cards: **Claude Code in the cloud** (the
   recommended way, a Claude Code scheduled task, picked to begin with) or
   one of the others. The card you picked is marked, and only its steps show,
   under a title with the same name, with what to copy and where to paste. Who it runs as, which roles it
   starts and its task size are filled in from **Who works here**; you don't
   type them.
3. Follow the steps and press **Save and test**. The row under **Your
   agents** shows the test's result.
4. The new agent shows **Waiting for work** until its first start, under
   **Builders**, **Reviewers** or **Planner** by its role. The
   page shows when the next run is due. If nothing happens within 10
   minutes after that, the page lists what to check.

Check Today after a day. **Working now** should show two tasks (open **Details** on each to see
which agent has it). If both wait while tasks are in **Up next**, the
pace is holding them: see [Concepts](../concepts.md#pace-why-an-agent-waits).

On Team, each role's line counts runs, not accounts: one agent running three
tasks is "3 working", and it says whether "1 more would help" or it is "enough for now".

Next: [How to pause one agent](pause-one-agent.md), or
[Troubleshooting](../troubleshooting.md).

Under **How agents start**, each launcher is named by its kind and where it
runs (for example "Webhook at ci.example.com"), with its role and size under
it. A launcher with the same kind, role and size as another says "Same as …":
one is enough, so remove or change one. Next to "Runs that did nothing",
**What to change** opens the setting that lowers it.
