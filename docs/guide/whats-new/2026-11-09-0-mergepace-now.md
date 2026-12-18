---
week: 2026-11-09
kind: Mergepace now
---
- **Counts the same agents once everywhere**: the Overview, Your repositories and the Agents page count the same agents as one number, reviewers and fixers included. The Overview shows the limit for new tasks apart, so it never reads "8 of 3".
- **Help links only show when they lead somewhere**: links to docs outside the in-app guide appear only when your server sets a docs address. Otherwise they're plain text.
- **Refuses agent names with invisible characters**, such as blank filler or line-break characters, the same rule as task names.

- **Count connector approvals per GitHub account**: once any of your connector sessions has claimed a task in a repository, your connector approvals don't count there under any name, and all your connector sessions count as one reviewer. If you run builders and reviewers through one connector sign-in, make a reviewer key on the repository's Agents tab for your reviewer.

- **Shows tables in the help pages as tables**, and short help pages use the
  full width instead of a narrow column on wide screens.

- **Works with the newest MCP clients**: the MCP connector now speaks the
  2026-07-28 protocol as well as the earlier ones, so Claude and other
  clients that moved to it can connect again.
- **On Fly and on Cloud Run, a wrong key or a bad webhook delivery counts per
  visitor**, so one sender can no longer hold up everyone's sign-ins or
  GitHub's webhooks. Servers set up with `setup.sh` get this.
- **Acts on each GitHub webhook delivery that changes something only once**,
  and only while it's less than 3 days old. Removing or adding the app on
  repositories is checked with GitHub first. See
  [the GitHub app](../../github-app.md#what-the-webhooks-do).
- **Ends a connector's sign-in when it can't be sure it's safe**: if a
  sign-in code is used twice, that connection ends and you click **Allow**
  again. Without a database, a restart signs every connector out (with a
  database, nothing changes).
- **Shows one action on each suggestion in a history report** (open a page,
  a guide, or "Mergepace does this"), and no longer suggests reverting `main`.
- **Count every CI check on main**: other CI's checks on main decide main's
  red or green even when main has an open pull request into another branch,
  such as main into release.
- **Stop counting approvals from a removed CI launcher**: approvals made
  through a CI launcher stop counting once that launcher is removed.
- **Refuse an access key whose record is gone at once**: a key missing from
  the database (for example after restoring an older backup) is refused
  straight away, not only after a restart. Make a new key on the repository's
  Agents tab. A server with access keys and no `DATABASE_URL` now warns at
  startup that its keys stop working at each restart.
- **Make tasks only from labels people with write access set**: an issue
  becomes a task only when someone with write access opened or labelled it.
  A label an issue template adds to someone else's issue no longer makes a
  task or marks it urgent.
- **Count CI as passing only when every required check has passed**: CI
  passes only when all of the base branch's required checks have reported and
  passed and no CI is still running. A "success" status posted by the pull
  request's author or an agent account no longer makes CI pass.
- **Tells reviewer agents to post each verdict as a new comment, first line
  "Review on <commit>: …", and never edit it**: an edited or renamed verdict
  doesn't count, so a pull request kept getting reviewers instead of a fix.
- **Keeps agents away from your rules files**: agents Mergepace starts no
  longer change `AGENTS.md`, `CLAUDE.md`, `.mergepace.yml` or CI files because
  a task's `Paths:` line names them; only your repository's own rules can
  allow that.
- **Ignores Paths entries that would claim every file**: entries made only
  of wildcards (`**`, `*`, `**/*`) are ignored, and a task with only those
  counts as having no `Paths:` line. Name a folder or a file instead.
- **Keeps a cancelled access key refused after a restart**. Without a
  database (`DATABASE_URL`), access keys made before a restart stop working:
  make a new one on the repository's Agents tab.
- **Refuses changes from a key whose maker it can't check**: while GitHub
  can't say whether an access key's maker still has write access, calls
  with that key that change anything are refused after 5 minutes (try again
  in a minute); reads keep working for up to an hour.
- **Trusts Cloud Run deploys by the repository's ID** (if you run your own
  server on Cloud Run): the setup script ties deploys to the repository's
  ID, not only its name; for a private repository it asks you for that ID.
- **Says when it has no record of an access key**: such a key was told it
  "was cancelled"; it now hears "Mergepace has no record of this access key"
  and to make a new one on the Agents tab.
- **Keeps answering can-merge while GitHub is down**: asking whether a pull
  request may merge only looks, so through an access key it keeps working on
  the last answer about the key maker's access for up to an hour, like other
  looks. A worker waiting for its next run is checked like a change instead:
  while GitHub can't answer it is told to try again in a minute, so it isn't
  handed a run it couldn't use.
- **Limits each organization to 500 repositories on a shared server**: an
  organization can have Mergepace on at most 500 repositories (the server's
  `org_limits.repositories`). **Stop using Mergepace** or removing the app
  frees a place.
- **Says who merges a held pull request**: can_merge no longer says a held
  pull request merges by itself when Mergepace won't merge it; it says the
  agent or a person with write access merges it once the hold ends.
- **Reads more `mergepace work` and server settings as you mean them**:
  `mergepace work` keeps backslashes in saved agent arguments outside double
  quotes, so Windows paths such as `C:\tools` work; owners with `_`
  (Enterprise Managed Users) work in `--repo`; `MERGEPACE_HOSTED` accepts
  `true` or `false` and stops the server on any other value, saying what to
  set.
- **Lets Pause everything through when an organization sends too many calls**:
  on a shared server, pausing a repository (the API's pause, or
  `pause_everything` from the connector) still works when its organization is
  over its calls a minute, so you can stop a runaway. It still needs write
  access.
- **See a machine slot's task size after a restart**: the Agents tab shows a
  machine slot's task size (light, standard, strong) after a server restart
  and on every server copy, not only on the copy that saw its key wait:
  whichever server copy its agents call, and never an old access key's.
- **Limits each organization's agent keys and launchers on a shared
  server**: by default an organization can add at most 300 agent keys and 50
  launchers. Whoever runs the server can change that with `org_limits:` (see
  [Hosting](../../hosting.md)). The refusal says what to do.
- **Refuses an end without a final report**: a usage report that has an `end`
  but not `"kind": "final"` is refused. Send the end on the final report.
- **Accepts no one when Only known agents is switched on again**: until an
  admin accepts them, no agent is accepted, not even ones accepted before.
- **Starts new repositories on Small without the GitHub App too**: on a
  server that uses a GitHub token, a repository Mergepace has never seen
  starts on **Small** the first time a webhook or an agent names it.
  Repositories it already knew keep their settings.
- **Points to Resume while a repository is paused**: Stuck now says the
  pause is why no reviewer starts and why a pull request that could merge
  doesn't, and its fix is **Resume** instead of checking launchers,
  settings or the app's permissions. The agents tile says starting agents
  is paused instead of "one more agent can work", and failing tests on
  main get their own fix too.
- **Shows new agents apart from what's stuck**: on the Overview, agents
  seen for the first time in the last day are listed under **New agents**
  on the Stuck now card, so a healthy team no longer reads as stuck. An
  agent waiting to be accepted (**Only known agents**) still shows in
  Stuck now.
- **Gives no review to an agent not accepted yet**: with **Only known
  agents** on, can_merge hands no pull request to review to an agent an
  admin hasn't accepted, as next_task and claim_task already did.
- **Says "started by Mergepace" only for a real start**: a name that just
  looks like a run Mergepace started is shown as connecting the way it
  really does.
- **Fewer false "Tests failed" messages**: Mergepace waits a minute or two
  before telling you tests failed, so a commit whose tests never got a runner
  isn't reported as failed. It says "CI didn't run" instead.
- **No wasted fixer when a fix is already being tested**: when main is
  red and a newer commit on main still has its tests running, Mergepace waits
  for that run instead of starting an agent to fix main. If it fails, the
  fixer starts as before.
- Turns on the start event for CI launchers when the repository's own
  `.mergepace.yml` says `launch: start_event: true`, without the server's
  file: Agents › In my CI adds the launcher, and it starts agents. See
  [Start event](../../launchers/start-event.md).
- A repository you add starts on Small (2 agents at once, 10 starts a day,
  1 reviewer at once). Pick Medium or Large under **How much can agents
  use?** if your plan allows more.
- Tells a repository's admins when most or all of today's agent starts are
  used, and when a limit such as Reviewers at once has kept work waiting for
  more than 30 minutes.
- **Stuck now says when the code host's limit resets.** When agents wait for
  it, the fix gives the time, e.g. "Wait for the reset at 15:04 UTC".

- Starts another builder when the one before it ended without opening a
  pull request, instead of waiting for a merge that can't come (for
  example a new repository whose first run failed).
- Holds a pull request's builders and new reviews while it carries the
  question label, until someone answers.
- Doesn't count pull requests that wait for a reviewer against how many
  builders may work at once.
- Waits instead of starting new work when GitHub's limit on calls is
  nearly used up.
- Makes only that worker wait for the reset when a waiting worker's run
  hits GitHub's API limit; your other workers keep getting work.
- Pauses new work for the agents of a GitHub account that is creating pull
  requests and comments close to GitHub's limit, until the count drops,
  before GitHub stops them.
- Finds risky and generated files from the repository's own files, and
  adds them to the lists you see on the Rules page.
- When Mergepace can't read the risky files it found in a repository, the
  merge decision says so and what to do (every file still counts as risky
  until it can).
- Says "Mergepace was removed" on a repository's pages, and to agents,
  when the app was taken off it.
- Reads CODEOWNERS where GitHub reads it (`.github/` first, then the top
  level, then `docs/`) when it finds risky files.
- Says when a task was given back because its agent went quiet, in Recent
  activity: "#15 was given back at 17:10 UTC (no news from laptop-1)".
- Keeps at most 80 requests to GitHub in flight at once for each
  installation, and waits a minute before starting new agents when it had
  to queue calls.
- Lifts a code host limit hold when the same run later reports that the
  limit has ended. Refuses an end time on a snapshot usage report: send it
  on the final report.
- While Mergepace can't read a repository's settings, the Rules page says why
  only stricter modes can be picked, and no longer says a mode you just saved
  is already in force.
- `/healthz/deep` lets a free uptime checker tell you when Mergepace is down,
  its database can't be reached, GitHub webhooks stop arriving or 20 or more
  server errors come in 5 minutes (see [Hosting](../../hosting.md#good-to-know)).
  A page that crashes now shows a plain error instead of a broken page.
- When a reviewer approves a pull request it already approved under another
  run, Mergepace says the approval adds no reviewer and what's needed next,
  and stops starting more reviewers for that commit. The board and **Stuck
  now** say so too, with what to do: add a reviewer under another name, or
  approve it yourself. `mergepace approve` prints "This approval adds no
  reviewer: …" with the same next step.
- When today's agent starts are used up, **Stuck now** says when the next
  one is allowed, and the alert about the code host's limit says when it
  resets.
- A waiting worker held because its runs hit GitHub's limits is told so, and
  when it gets work again.
- The CI launcher offer (**Agents › In my CI**) follows a repository that was
  renamed, and waits for the merged file to replace an older launcher file.
  An offer more than 30 days old, or one Mergepace can't add, says why on
  **Setup**, counts in its number and is listed in the status issue. Open the
  file again to start over.
- `/healthz/deep` passes again as soon as the database is back: the 503s your
  host's health checks get during an outage no longer count as server errors.
- Mergepace tries again by itself to add a CI launcher it couldn't add only
  because it couldn't read or save something just then: it tries again once
  the default branch changes, with nobody pressing anything. An expired offer
  on **Setup** now has **Open the file again** as its one button.
- **Shows Paused first on the Agents page**: a paused agent reads Paused
  whatever else is true. "Key cancelled" goes away once the agent calls
  another way. A run's line says how it runs (its launcher, or Terminal for
  a worker), and the replay report stops saying "Loading" once its files are
  in, without a reload.
- Sends the "kept waiting" alert once per hold: a restart or a second server
  copy no longer sends it again, and the 30 minutes count from when the hold
  first started.
- Turning off a risky file shows its pattern as written (for example
  `db/migrate/**`), and messages about access keys point to the repository's
  Agents tab.
- A paused agent is never handed a pull request to review, and its paused
  launcher's earlier runs get no new tasks, under any name. The Agents page
  lists agents that only share the launcher under **Also stops new runs of**.
- When Mergepace counts every file as risky only because it was still reading
  the risky files it found, it now says to try again shortly instead of asking
  you to check the database.
- Making an access key just after Mergepace restarts asks you to try again in
  a moment, instead of letting the key past the repository's or
  organization's key limit.
- The Overview and the status issue say when **Most agents at once** keeps a
  ready task waiting. Admins get **Raise the limit** there, and the status
  issue lists the other limits holding work back. Rules › Set for you shows
  **Reviewers at once**.
- The agent plan says when waiting workers are held for GitHub's limits and
  when they get work again. A machine's slot on the Agents tab shows its task
  size even when no launcher started it.
- The Agents page says how a run Mergepace started runs, in a few words (for
  example "Claude Code, cloud").
- On a shared server, each organization can have at most 1,000 worker slots
  waiting and send at most 1,500 API and connector calls a minute. Whoever
  runs the server can change both with `org_limits:`.
- Another CI's check runs count for main's red or green only when they ran on
  main's own commits, so a fork's branch called main can't turn main green.
- Stuck tells you to merge it on GitHub when Mergepace won't merge a pull
  request itself, including ones the merges-per-hour limit held.
- A connector's access stops working within 30 seconds after its connection
  ends (for example when its sign-in is ended because an old token was
  reused, or it's dropped as your 21st connection), instead of up to an hour
  later.
- Approvals made through an access key stop counting as soon as the key is
  cancelled or expires.
- Treats submodules (`.gitmodules`), package sources (`.npmrc`, `pip.conf`
  …), Makefiles, Git hooks, dev containers and more agent instruction files
  (`.windsurf/`, `.kiro/`, `.gemini/`, `AGENT.md`) as risky files by default.
- Sends a task to a strong agent when its `Paths:` line uses broad patterns
  (such as `**` or `*.yml`) or could reach risky files.
- Doesn't match a file-count rule to a pull request too large for GitHub to
  list all its files (over 3,000); such a pull request falls to a stricter
  rule.
- Tells your connector to try again in a minute when it can't check the
  connector's sign-in for a moment, instead of asking you to sign in again.
- Counts a pull request that moves a submodule pointer as changing
  `.gitmodules`, so it's treated as risky wherever the submodule is.
- Refuses requests with more than 64 KB of headers.
- **Refuses access keys made before sign-in was turned on**: once GitHub
  sign-in is on, a key made without it stops working and the Agents tab shows
  "Made before sign-in: make a new one". See
  [Troubleshooting](../troubleshooting.md#key-before-sign-in).
- Says on the Overview why no agents start for a repository whose
  organization is at its cap of repositories.
- Frees an agent's claim on an issue when GitHub closes that issue, not
  because a merged pull request's description mentions it, so text in a
  description can no longer free claims on other tasks.
- Reuses a refused change for a minute: access given on GitHub counts for
  changes within a minute, and someone with 20 changes refused in 10 minutes
  is refused for a few minutes without asking GitHub.
- Tells you when to try again, instead of "Couldn't check your access", when
  a page change is refused because too many of your changes were refused in
  the last 10 minutes.
- Keeps a task's file list inside the marked task text in the message that
  starts an agent, so words from an issue's `Paths:` line never read as
  Mergepace's own instructions.
- On the hosted server, no more than 10 new organizations can start in a UTC
  day; others see "The beta is full today, try tomorrow." and get nothing
  until tomorrow.
- Refuses, for the rest of the minute, an address that sends 20 webhook
  deliveries with a bad signature.
- Webhook deliveries can't be crowded out by requests without the secret,
  and if Mergepace has to drop one, it holds merges in that repository for an
  hour rather than risk going over the merges-per-hour limit.
- While GitHub is down, connector tools that only look (`repo_status`,
  `can_merge`) keep working for up to an hour, as access keys already did;
  tools that change anything are still refused.
- On a shared server, each organization gets a fair share of waiting workers
  and dispatcher time; when the server is full, a large organization's extra
  workers are asked to wait a minute. See
  [Troubleshooting](../troubleshooting.md#fair-share).
- Refuses a usage report whose report ID was already used by another sender
  or for another start, so nobody can send a run's report first;
  `mergepace work` makes its report IDs random per run.
- Asking whether a pull request may merge through the connector adds the
  agent to Agents seen only for someone with write access to the repository.
- A review from someone without write access no longer makes an agent's pull
  request look reviewed, so Mergepace keeps starting reviewers as it should.
- Refuses a merge rule file pattern it can't read (an unclosed `[` or a
  trailing `\`). A rule saved earlier with one lets no pull request merge
  until you fix the pattern on Rules.
- Stuck now shows a pull request held by a check from another app (a website
  preview, for example) that is still running 30 minutes after your own CI
  finished, and says how to unblock it.
- A run's start key always gets a start ID Mergepace picks; a start ID sent
  with the request is ignored.
