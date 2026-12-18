# Linear issues as tasks

**Not available yet.** Linear can't be turned on in Where tasks come from yet, so the settings below have nowhere to go. To send its issues to agents meanwhile, use the [webhook](../tasks.md#from-a-webhook).

If your team keeps its work in Linear, Mergepace can hand out your Linear issues to agents. It reads the open issues of one team that carry a label, and when a pull request that names an issue merges, it moves that issue to the team's "done" state.

## What to set

| Setting | What to put | Default |
| --- | --- | --- |
| Team | The team's key, such as `ENG`: the letters before the dash in an issue's ID (`ENG-123`). | none: you say it |
| Label | Open issues of the team with this label are the tasks agents can take. | `agent-ready` |
| API key | A personal API key (see below). Paste it once; Mergepace keeps it sealed and never shows it again. | none: you paste it |

Most people set the team and the key and leave the label.

## The API key

In Linear, open Settings, then Security & access, and create a **personal API key**:

- **Permissions: Read and Write.** Linear has no key that can only move issues, so Write is needed for the one change below. Mergepace uses the key for two kinds of call only.
- The key acts as the person who made it: use an account that can see and edit the team's issues. A shared account made for Mergepace keeps the changes easy to spot.
- If you revoke the key, Mergepace says it can't read Linear and asks for a new one.

## What Mergepace reads and writes in Linear

- **Reads:** the open issues of the team that carry the label (a page of 100 at a time, oldest first). "Open" means any state that isn't completed or canceled. From each issue it takes the ID, title, link, description, priority and the date it was created.
- **Writes:** nothing, until a pull request that names an issue merges. Then it moves that one issue to the team's first "completed" state (the one that comes first in the team's workflow, usually "Done"). An issue already completed or canceled is left alone. It never touches an issue of another team, and never creates, edits, labels, assigns or comments on one.

## Writing a task

- Put the label on the issue when it is ready for an agent.
- Name the files it touches on a `Paths:` line in the description (`Paths: api/users.go, web/**`), so two agents never change the same files at once. An issue with no `Paths:` line is still handed out.
- Say what finished looks like after a `Done when` heading or line: Mergepace shows it to the agent.
- **Priority:** use Linear's own priority. Urgent goes first, then High, then Medium; Low and No priority are the same to Mergepace.
- Oldest issues go first.

## Ending a task

Name the issue in the pull request's description, after a closing word:

```
Fixes ENG-123
```

`Closes`, `Resolves` and `Done` work too. When the pull request merges, Mergepace moves `ENG-123` to done. Doing it again does nothing, so a pull request that merges twice does no harm. Only issues of the team you set are changed.

## Good to know

- Free text from Linear (titles, descriptions) is only data for the agent: it never changes Mergepace's rules or permissions. Only the label, the `Paths:` line, the `Done when` text and the priority are read as facts.
- The key is only sent to Linear's API address.
- If your issue IDs look like Mergepace's own task refs (`ENG-12`), the Linear source owns them while it is on, and Mergepace's own list refuses a ref Linear owns.
