# Start by a label (Jules)

Some agents start by themselves when an issue gets a label. Jules is one:
it starts on the label `jules`. With this kind, Mergepace adds the label for
you when a task is free, so you paste no key and no address.

## What Mergepace does

When it needs a builder and a task is free, Mergepace:

1. picks the task it would hand to any connected agent;
2. claims it under the agent's name (the label, e.g. `jules`);
3. adds the label to the task's issue.

The agent starts on the code host's side. While the launcher exists, its label
counts as taken (like `agents.labels` in `.mergepace.yml`), so no other agent
is handed an issue that carries it. Its pull requests count as agent work: an
agent's own app account (a login ending in `[bot]`) is already one.

This kind starts **builders only**. It never starts a reviewer.

## Needs Issues: write

Adding a label writes to your repository's issues, so the Mergepace GitHub
App needs the optional **Issues: write** permission (Setup, Optional). Without
it, Mergepace marks the launcher broken: "Mergepace can't manage labels here
yet: turn on Issues: write (Setup, Optional)." The claim is given back, so the
task isn't held. Turn the permission on, then test the launcher again.

## Add it

Through the API (`POST /api/v1/launchers`): `kind` is `issue_label`, `url`
holds the label (1 to 50 characters, no commas) and `secret` is left out
(Mergepace keeps none). The label must already exist on the repository.

Not wired in yet: the Team page's form and the add API accept this kind
once the web side lands; see the pull request for #262.
