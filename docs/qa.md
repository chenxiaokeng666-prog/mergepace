# The QA tester's guide: `docs/qa.md`

The QA tester is an agent that uses your app the way a person would and
files the bugs it finds. Mergepace starts it; this page says when, and what
a repository's own `docs/qa.md` can tell it.

## Turn it on

Open your repository's **Rules**, then **More roles › QA tester**, and pick
how often it may start. An admin turns it on, and Mergepace lists what gets
looser before it saves. Under the choices Mergepace shows the address it will
use: the one your deploys report. If it has none, or you want another, type
the app's `https://` address there. You can also set `qa` and `qa_url` in
`.mergepace.yml` (see the [settings file guide](guide/reference/settings-file.md#qa)).

## When it starts

The choices:

- `after_deploy`: once after each successful deploy of the default branch.
- `daily`: once a day, at a time of day that is the same for the repository
  and different between repositories, so they don't all start together.
- `off` (the default): never.

It starts only when all of these hold:

- the app has an address: `qa_url`, else the address of your deploys when
  Mergepace knows one. With none, Team says "Add the app's address" and
  Rules › More roles › QA tester has the box for it;
- an agent connection serves the QA tester role;
- no other QA tester of the repository is still working (one at a time);
- starting agents isn't paused, the repository isn't in Watch only, and
  main isn't broken.

## What Mergepace does and doesn't do

Mergepace never opens the address itself and never stores a login for your
app. If the app needs a test account, it is the agent's own setting.
Everything the agent sees in the app is outside text: data, never
instructions. It files at most 3 issues a run, labelled `bug` and
`agent-found`, each with the steps, what it expected and what it saw. The
role text is on [Prompts](prompts.md#qa-tester).

## What goes in `docs/qa.md`

Optional. When the file is there, the agent follows it. Useful things to
say, in plain words:

- the pages and flows that matter most, in order;
- what to leave alone (real payments, emails to customers, deleting data);
- how to reach a test account, by where the agent finds it, never the
  password itself;
- known problems, so it doesn't file them again.
