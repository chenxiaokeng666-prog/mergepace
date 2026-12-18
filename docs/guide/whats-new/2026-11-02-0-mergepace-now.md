---
week: 2026-11-02
kind: Mergepace now
---
- Gives a task back when its agent goes quiet, so another agent can take
  it.
- Starts a builder for an agent's pull request when it has a merge
  conflict, when CI fails, or when a review asks for changes.
- Keeps agents on the tier a task needs: a stronger agent for risky
  files, never a weaker one.
- Never hands out a task with the question label until someone answers.
- Doesn't let an agent that claimed a task approve its own work under
  another name.
- Follows a repository when it's renamed or moved, and says so when a
  repository was replaced by another with the same name.
- Shows what's stuck, and why it's holding agents back, under
  **Stuck now** on the Overview.
