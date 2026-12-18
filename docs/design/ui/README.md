# UI redesign (v4, approved 2026-10-31)

> **Amended 2026-11-28** (owner; docs/design/orgs): every page's header shows "organization › project › repository" as links, and the switcher always ends with **New project** and **New organization**, with one repository too. The home always lists projects, with one repository too (replaces "with one, it opens directly" under All repositories below). Organization pages have the tabs **Projects · Linked · People · Rules · How much**.

Goal: Mergepace is simple to use and complete. Everything is easy to see and to change. Every manual step is automated where Mergepace can do it, and where it can't, the screen shows the exact steps for that platform and system.

The mockups are in [`mockups/`](mockups/), one file per screen, each holding the exact wording. They use a small template language: `{{hole}}`, `<sc-for>`, `<sc-if>`, with the data in each file's `renderVals()`. Read them as a spec, not as code to copy. Most have an "Example state" in `data-props` that shows their other states (empty, error, read-only…). Values in brackets, such as `[N]`, are data.

They went through two rounds of four independent reviews (first-time user, completeness, feasibility, accessibility), a closing check, and a walk through ten end-to-end journeys (first use to first merge, approvals, failing tests, rule changes, keys, each agent platform, pausing, switching and signing out, read-only people, setup breaking later).

> **Amended 2026-11-07** (docs/design/hosts): the home lists projects (`/`), a project has its own pages (`/p/{id}`: Overview, Tasks, Rules, Agents, Usage, Setup), repositories open inside their project, first run is the "New project" flow, and host names, nouns and links come from the code host adapter ("Open on [host]"). Where this file says otherwise, the hosts design wins.

> **Amended 2026-11-20** (owner): the layout, saving model and words changed. See "Layout (amendment, 2026-11-20)" at the end of this file and the mockups in `mockups/launch-2026-11/` (build now) and `mockups/after-launch/` (Today · Team · Rules, after launch). Where this file says otherwise, that section wins.

## Screens

| File | Screen | Route |
| --- | --- | --- |
| `SignIn.dc.html` | Sign in (GitHub, or the server's password), signed out, wrong password | `/login`, `/signed-out` |
| `Org.dc.html` | Your repositories, grouped by project, problems first: totals (usage included), what to change (top suggestions), where the time went; first-run steps when none is installed (see [`../stats/README.md`](../stats/README.md) and [`../usage/README.md`](../usage/README.md)). With more than one organization, groups sit under their organization. Example state `scope` also draws an organization's and a project's Overview tab (see [`../projects/README.md`](../projects/README.md), "Getting around") | `/`, `/o/{owner}`, `/o/{owner}/p/{project}` |
| `Main.dc.html` | Repository › Overview | `/r/{owner}/{name}` |
| `Report.dc.html` | Repository › Report and history: what to change (every suggestion and alert), where the time went, wasted work, usage, agents, tests on main, files, everything that happened (see [`../stats/README.md`](../stats/README.md) and [`../usage/README.md`](../usage/README.md)) | `/r/{owner}/{name}/report` |
| `RulesSimple.dc.html`, `RulesCustomize.dc.html` | Repository › Rules: one choice and "Set for you"; Customize by picking (amendment "Rules and settings without typing", 2026-11-06; wins over `Rules.dc.html`) | `/r/{owner}/{name}/rules`, `/r/{owner}/{name}/rules/customize` |
| `Rules.dc.html` | (earlier) Repository › Rules (three questions on who may merge, try it, the lines under Advanced, how work is handed out, reviewers, more settings) | `/r/{owner}/{name}/rules` |
| `Connect.dc.html` | Repository › Agents (your agents, add an agent for each platform and system, access keys) | `/r/{owner}/{name}/agents` |
| `Setup.dc.html` | Repository › Setup checklist | `/r/{owner}/{name}/setup` |
| `Menus.dc.html` | Switcher (organizations, their projects and repositories) and account menu, open | header |
| `Levels.dc.html` | An organization's Projects tab (making a project with its repositories, moving, deleting) and Rules, Agents and Usage tabs, a project's Rules, Agents and Usage tabs, and the linked "from" and "locked" markers on a repository's Rules (see [`../projects/README.md`](../projects/README.md), "Getting around") | `/o/{owner}/projects`, `/o/{owner}/rules` (and `/agents`, `/usage`), `/o/{owner}/p/{project}/rules` (and `/agents`, `/usage`) |

The routes are the new ones. Today's `/r/{owner}/{name}/history`, `/settings`, `/settings/merge`, `/connect` and `/replay/{id}` move there, and the old ones redirect to the new ones (new work item 17). Only `/`, `/login`, `/signed-out` and `/r/{owner}/{name}` exist today.

Every repository screen has the same header, the same four tabs (Overview, Rules, Agents, Setup) with the Setup count, and an "Open on GitHub ↗" link. Amended 2026-11-01: it also shows where the repository sits, as links ("Organization fabrikam › Project Mobile app"), and organizations and projects have tabs of their own (Overview, Projects for an organization, Rules, Agents, Usage).

## Rules that apply everywhere

- Plain words. Say "tasks taken", "tests pass" and "access key", not "claims", "CI green" or "token". File paths, commit IDs and session names go behind "Details".
- One filled main button per screen. Other actions are outlined buttons. (More in "Setup in the fewest steps, and the same everywhere", section 2.)
- Controls have a 3:1 border (`#8A8883`), a visible focus outline, and are 44px tall on phones. Pages have `<main>` and a skip link. Nothing relies on colour alone.
- Grids use `repeat(auto-fit, minmax(…))` so they fit a phone.
- Every list has an empty state that says the next step. Every error says what to do next.
- Never claim more than the code does (see "Decided" below).

## Decided

- **New GitHub App permission:** only Issues: write. It's optional and lets Mergepace create the task label and add the `jules` label.
- **Files on GitHub:** launcher workflows and similar files open on GitHub's new-file page already filled in (`/new/<branch>?filename=…&value=…`), with a Copy fallback. Mergepace never writes code (amended 2026-11-07, docs/design/trust: except reverts a person asks for with "Undo this merge", and the opt-in auto-revert).
- **Agents:** Pause and Resume, and on the repository page Accept and "Only known agents" (a new agent gets no work until an admin accepts it). A paused agent gets no new tasks. There's no "Remove": connector sign-ins are shared. (This is about agents. **Launchers** have Pause and Remove: owner, 2026-11-01; see "UX review amendments".)
- **Access keys:** listed and cancelled one at a time (#12). "Cancel every key" works on one repository. The prefix is `mpt_`.
- **Rules:** the screen starts with three questions; the rule lines sit under "Advanced" (see "Rules: three questions" below). Saved with a Save/Discard bar, plus "Restore the previous version". No auto-save. (Amended 2026-11-06: one choice that saves at once unless looser, and Customize; see "Rules and settings without typing".)
- **Copilot:** steps only. People assign issues to Copilot; Mergepace counts an assigned issue as taken.
- **Report:** observations are text only. No "Do it" buttons and no savings figures. Amended 2026-10-31 (stats design): each suggestion may carry one link that opens the page where the setting is (it saves nothing), and shows the numbers it was made from.
- **Require the check:** it checks the GitHub plan first. Mergepace only edits its own ruleset, and there's a "do it by hand" fallback.
- **One-person repositories:** agents open pull requests under the owner's account, so the owner can't approve them on GitHub. Where a rule needs people, the Overview says so and offers "Add a reviewer account" or "Change the rule". Rules warns when an answer or a line needs more people than can approve.
- **Who merges:** the builder's instructions start with "merge your pull requests that Mergepace says may merge". The Overview lists pull requests on their way and says who merges each one.
- **Access:** making keys, pausing agents and approving through Mergepace need write access. Changing rules and setup needs admin access. Everyone else sees read-only screens.

## Rules: three questions (amended 2026-10-31)

The owner found the rule lines too hard to read. The Rules screen now starts with three questions, and the lines move under "Advanced: the N lines behind your answers" (collapsed). Answers and lines are the same rules, so either view can be edited. How rules decide doesn't change; work item 19 adds the code that turns answers into lines and back, the new presets and the new default.

### The questions

1. **What may agents merge on their own, once tests pass?** Nothing / Only docs (changes only to `docs/**` and `**/*.md`, up to 300 lines) / Small changes (up to 300 lines and 15 files) / Everything (except risky files or open security alerts). The 300-line cap on "Only docs" is a deliberate, stricter choice: a large docs change still gets a review.
2. **Who approves everything else?** A reviewer agent / People, with how many (1 to 10, default 1). Not asked when answer 1 is "Everything": nothing else is left to approve. When answer 1 moves off "Everything", question 2 shows the answer last chosen on this page, or "A reviewer agent".
3. **Changes to risky files need:** A reviewer agent / People, with how many (1 to 10, default 1). "Which files?" opens the risky-files list, with "Back to the default list".

Under the questions (and only there), one line: "Always on: while tests are failing, haven't finished, or none have run, nobody merges. While a security alert is open (or alerts can't be read), the pull request is treated like a change to risky files. No tests run here yet? See Setup." It holds for every pull request, risky files included, because the tests line comes first (owner, 2026-10-31). With no tests at all, nothing merges: the link goes to Setup's "Tests run on pull requests" row (work item 1; the check run already says "no CI checks on this commit yet").

"People" means people who can approve pull requests on the code host, not the person who opened it. "A reviewer agent" is met as the Reviewers section says. Nothing in the questions names a code host. (The "on GitHub" and "GitHub account" wording in Reviewers and More settings should later come from the code host adapter's name; that's out of scope here.)

### From answers to lines

The answers always make these lines, in this order:

| # | Line | When it | Then | Stored as |
| --- | --- | --- | --- | --- |
| 1 | Tests not passing | has tests failing, still running or none run | Nobody merges it | `when: {ci: not_passing}`, `then: {kind: never}` |
| 2 | Risky files | changes a file in the risky-files list | answer 3 | `when: {touches: [the list]}` |
| 3 | Security alert open | has a security alert open, or alerts can't be read | answer 3 | `when: {alerts: some}` |
| 4 | Docs (only if answer 1 is "Only docs") | only changes `docs/**` or `**/*.md`, and is at most 300 lines | Agent merges it | `when: {only_in: ["docs/**", "**/*.md"], max_lines: 300}`, `then: {kind: agent_merges}` |
| 4 | Small change (only if answer 1 is "Small changes") | is at most 300 lines and changes at most 15 files | Agent merges it | `when: {max_lines: 300, max_files: 15}`, `then: {kind: agent_merges}` |
| | Anything else | | answer 2, or "Agent merges it" if answer 1 is "Everything" | `default` |

Answers 2 and 3 become outcomes: "A reviewer agent" is `{kind: reviewer_agent}`; "People, N" is `{kind: people, people: N}`. "Nothing" and "Everything" add no line 4, so the answers make 3 or 4 lines. A docs change over 300 lines falls to "Anything else". "Small changes" includes small docs changes. The line names are labels only.

Tests come first rather than adding "tests passing" to lines 2 and 3: every line keeps a single condition, so the lines read simply under Advanced and read back by plain comparison. Since line 1 decides while tests run, "Try it" and the Overview also say who will be needed once tests pass ("Waiting for: tests to pass (still running). Then a reviewer agent approves first."), from the same lines with tests counted as passing (`internal/web/merge.go` already makes that decision for `WaitsForCI`).

Saving after any change to the answers writes exactly these lines (and removes any others). Changing a line under Advanced (its conditions, outcome, order, a new line or a removed one) changes the rules directly; the questions then show whatever reading back gives.

### Errors

Checked as you go and again on Save, with the same limits as `mergerule.Validate`. Each field with a problem gets a red border, `aria-invalid="true"` and a message tied to it with `aria-describedby` (set only while the field is invalid; "Which files?" always points to its help text). Save doesn't save while there's a problem: the bar says "You have changes that aren't saved, and N answers need fixing first (marked below). Save takes you to the first one." and focus moves to the first one. Numbers are kept as typed, never quietly changed.

- How many people (questions 2 and 3): "Choose a number from 1 to 10."
- Which files? The list splits on spaces, commas and new lines (like `words()` in `internal/web/merge.go`), so a pattern can't hold a space or a comma.
  - Empty: "Add at least one file pattern, or choose "Back to the default list"."
  - More than 150: "Keep to 150 patterns or fewer (this list has N). Remove some, or choose "Back to the default list"."
  - Longer than 200 characters: "A pattern can be at most 200 characters. Shorten the one starting "…"."
  - Hidden characters: "Remove the hidden characters from the pattern starting "…"."
  - A pattern the matcher can't read (`path.Match` returns `ErrBadPattern` for one of its segments, such as an unclosed `[`): "This pattern can't be read: "…". Check its [ ] brackets and \ characters, or remove it."

### Reading back

When the page opens, and after every change under Advanced, Mergepace reads the saved (or edited) lines back into answers. A line "is exactly" a given line when its whole condition equals that line's: every field matches, pattern lists are compared as sets (ignoring case and order), and any other field that is set, including fields added later, means it isn't.

1. Ignore line names and the Reviewers list.
2. Lines 1 to 3 must be exactly the table's lines 1 to 3: tests not passing with "Nobody merges it"; "changes these files" with any non-empty list (it becomes the "Which files?" list) and "A reviewer agent" or "People, N" (answer 3); a security alert open with the same outcome as line 2. Otherwise: "your own rules". These lines are never dropped.
3. Look at "Anything else":
   - "Nobody merges it": "your own rules".
   - "Agent merges it": answer 1 is "Everything". The rest starts at line 4.
   - "A reviewer agent" or "People, N": that's answer 2. If line 4 is exactly the Docs or the Small change line with "Agent merges it", answer 1 is "Only docs" or "Small changes" and the rest starts at line 5; otherwise answer 1 is "Nothing" and the rest starts at line 4.
4. Every line in the rest must have the same outcome as "Anything else" (same kind, same number of people), whatever its conditions. Such a line changes no decision: whichever of them fits, the result is the same as "Anything else". A Docs line left after "Everything" is one of these. If any line in the rest has a different outcome: "your own rules".

If reading back works, the questions show those answers. The lines found in step 4 stay saved and are shown under Advanced with a note: "This line changes nothing: "Anything else" below gives the same answer. Saving answers to the 3 questions removes it."

If it doesn't, the questions and the "Always on" line are replaced by "You've written your own rules", the intro "These rules don't fit the three questions. In short:" (true whether they were changed under Advanced or come from `.mergepace.yml`), a sentence per line ("{line name}: {outcome}.", then "Anything else: {outcome}."), and an outlined "Start again from the 3 questions" button; Advanced opens. When line 1 isn't exactly "Tests not passing" with "Nobody merges it", a note says so: "Failing tests don't block every pull request in your rules: line N ({name}) comes before "Tests not passing"." (N is line 1), or, with no such line, "Failing tests don't block pull requests in your rules: no line says "Tests not passing: nobody merges it"."

If the lines are exactly one of the ready-made sets as they were before 2026-10-31, or that set with the tests line moved (or, for `people_only`, added) first, the intro reads "These are the older "{set}" rules, from before the three questions. In short:". Work item 19 keeps frozen copies of those three old sets for this sentence only (`Normalize` compares against the current presets, so it can't tell). The frozen copies keep the old 21-pattern risky-files list; the check accepts a risky-files line with either that frozen list or the current default list (lists compared as sets), so both a set saved before 2026-10-31 and an old `preset:` name resolved today are recognised.

"Start again" fills in the questions from the lines:

- answer 1: "Everything" if "Anything else" is "Agent merges it"; else "Small changes" if some line is exactly the Small change line with "Agent merges it"; else "Only docs" if some line is exactly the Docs line with "Agent merges it"; else "Nothing";
- answer 2: "Anything else", if it's a reviewer agent or people; else 1 person;
- answer 3: the outcome of the first line that is exactly "changes these files", if it's a reviewer agent or people (its list becomes "Which files?"); else 1 person with the default list.

Before anything changes, it shows a confirmation (focus moves to it). It compares the saved lines with the lines the filled-in answers make, and lists, in plain words:

1. "Filled in from your lines: "{answer 1}", "{answer 2}", "{answer 3}"."
2. Everything that gets looser, first. From strictest down: Nobody merges it, then more people before fewer, then a reviewer agent, then the agent merges it.
   - "Looser: {line} was {old}, now {new}." for "Anything else", the risky-files line and the security-alert line.
   - "Looser: line N "{name}" ({its conditions}: {old}) goes; those pull requests can now get {new}." for every removed saved line (no exactly equal line, same condition and outcome, in the new lines) whose outcome is stricter than {new}. {new} is the loosest outcome among the new lines that such a pull request could still reach: "Anything else" and every new line whose condition doesn't contradict the removed line's (a line needing tests not passing contradicts one needing tests passing; alerts open contradicts no alerts; opened by an agent contradicts opened by a person). This leans towards reporting "looser" when unsure. Example: removing "has the label do-not-merge: nobody merges it" while answer 1 is "Only docs" gives "…those pull requests can now get: the agent merges it."
   - Only when neither kind exists: "Nothing gets looser."
3. Every other removed saved line: "Removed: line N "{name}" ({its conditions}: {its outcome}). Those pull requests are decided by the questions instead." For a line that changes nothing (it and every line after it give the same as "Anything else"), the second sentence is "It changed nothing: "Anything else" gives the same." A line already named under "Looser" isn't repeated here.
4. "Moved: "Tests not passing" goes to the top, so failing tests block every pull request." when it wasn't first (the same words wherever this change is described); "Added: …" for a new line.
5. "Stricter: {line} was {old}, now {new}."
6. Risky-files list changes: "Which files? goes back to the default list" or the patterns added and removed (the first 5, then "and N more").

More "Looser" sentences, all listed first with the others:

   - "Looser: "{risky-files line}" no longer lists {patterns} ({old outcome}); those pull requests can now get: {new}." when patterns leave the risky-files list (the first 5, then "and N more").
   - "Looser: "{risky-files line}" now also lists {patterns}; for those pull requests it was {old}, now {new}." when patterns join it and the line is looser than what decided them before.
   - "Looser: "{name}" was {old}, now {new}." for a new line that gives a stricter-deciding pull request a looser outcome.
   - Counts say "1 file" and "1 line"; labels are compared and shown as a set ignoring case ("hold", not "hold or HOLD").

A saved risky-files list the questions can't save (a pattern that can't be read, which never matches) keeps the saved outcome and gets the default list; the confirmation says "Which files? goes back to the default list."

Then "Nothing changes until you save.", "Use the 3 questions" (filled) and "Keep mine". "Use the 3 questions" shows the questions with the Save/Discard bar and moves focus to question 1; Discard goes back to "your own rules". "Keep mine" closes it and moves focus back to "Start again".

### Ready-made sets and names in `.mergepace.yml`

They become "Quick answers" above the questions. Picking one only fills in the answers (unsaved, with the Save/Discard bar) and focus stays on it; the one that matches the current answers shows ✓ (hidden from screen readers, which hear `aria-pressed="true"`).

| Set | 1. Agents merge on their own | 2. Everything else | 3. Risky files | `preset:` name |
| --- | --- | --- | --- | --- |
| Only people merge | Nothing | People, 1 | People, 1 | `people_approve` (new) |
| Agents merge small, safe changes | Small changes | A reviewer agent | People, 1 | `small_changes` (new) |
| Agents merge when tests pass | Everything | (not asked) | People, 1 | `tests_pass` (new) |
| (the default, not a quick answer) | Only docs | A reviewer agent | People, 1 | `only_docs` (new) |

An existing `.mergepace.yml` never gets looser. The old names keep resolving to today's lines with the tests line first (failing tests block every merge, owner 2026-10-31) and with the current, longer risky-files list, which is only ever stricter:

- `people_only`: "Tests not passing: nobody merges it" (added first), then "Anything else: 1 person". It reads back as the older "Only people merge" rules.
- `low_risk`: today's six lines with tests first. It reads back as the older "Agents merge small, safe changes" rules.
- `agents_green`: today's lines with tests first, which are exactly the `tests_pass` lines, so it reads back as the answers.

`Preset()` and `config.go` keep accepting the old names, but `PresetNames` lists only the four new ones, so the page offers only the new sets.

"Only people merge" now also blocks on failing tests (decided, fine). "Agents merge small, safe changes" is looser than `low_risk`, which is why it has a new name: small changes, not only small docs and tests, merge without review, larger ones need a reviewer agent instead of 1 person, and risky files need 1 person instead of 2.

### Default for repositories that never chose rules (owner, 2026-10-31)

**1. Only docs, 2. A reviewer agent, 3. People, 1** (`only_docs`), which makes: tests not passing → nobody merges; risky files → 1 person; security alert open → 1 person; only docs, at most 300 lines → agent merges; anything else → a reviewer agent. This replaces today's default (`mergerule.Default()`, the `low_risk` preset), for servers whose `.mergepace.yml` has no merge section. It isn't a quick answer, so no quick answer shows ✓. The page says "This repository uses the server's rules. Nobody has saved rules for it yet." with no "Restore the previous version", and More settings has no "Use the server's rules here" button. Work item 19 must change `mergerule.Default()` to these lines and update `docs/merge-rules.md` to match.

### Kept

- The Save/Discard bar, "Restore the previous version" and "Undo the restore". The restore summary uses the questions when both versions read back ("question 3 was "2 people", now "A reviewer agent"") and line numbers otherwise.
- "Try it" now sits right under the questions, checking open pull requests against the rules on the page, saved or not, with a "Check" button for one number. Each result says what decided it: "Tests not passing", "Risky files", "Security alert open", "Only docs", "Small changes", "Everything" or "Everything else", or "Line N (name)" / "Anything else" in the "your own rules" state. An unknown, closed or merged number says: "There's no open pull request #N here: it may be closed or merged, or the number is wrong. Check the number, or pick one below."
- The one-person warning, under question 2 or 3 when its number is more than the people who can approve (besides whoever opened the pull request): "Only 1 person can approve pull requests here besides whoever opened them, so 2 people can never approve. Choose 1, or choose "A reviewer agent" (a reviewer account counts for that)." The same warning stays on lines under Advanced.
- Read-only for people without admin access: the questions, "Which files?" and the lines are shown but disabled, and "Start again" is hidden.
- The bottom "Advanced" card is renamed "More settings" so there's one "Advanced".

The mockup's example states (`edit`): `saved` (this repository after "Start again" and Save), `unsaved` (answer 1 changed to "Small changes"), `too_many_people` (answer 3 "People, 2"), `invalid` (answer 2 "People, 0" and an empty risky-files list), `server_default`, `redundant` (read back with a line that changes nothing), `everything` (question 2 not asked), `people_saved` ("Only people merge" with ✓), `custom` (this repository's lines today), `older_set` (the older "Agents merge small, safe changes"), `start_again`, `start_again_looser` (removing a "do-not-merge" label line is named as looser), `just_restored`; each with or without `readOnly`, and `tryIt` (`list`, `not_found`).

### Example: this repository

Its saved lines today are: risky files → a reviewer agent; security alert open → a reviewer agent; tests not passing → nobody merges; only `docs/**` or `**/*.md` and at most 300 lines → agent merges; at most 300 lines and 15 files → a reviewer agent; anything else → a reviewer agent. Line 1 is risky files, not tests, so step 2 fails and the page shows **"You've written your own rules"** once, with the note that line 1 (Risky files) comes before "Tests not passing". In Try it, #36 (risky, tests still running, reviewer approved) shows "Ready to merge" under these lines: that's the gap Alex closed. "Start again from the 3 questions" fills in **1. Only docs, 2. A reviewer agent, 3. A reviewer agent**. The confirmation says nothing gets looser, line 5 "Small change" goes (it changed nothing) and "Tests not passing" moves to the top. After Save the lines are the 4 from the table, and the questions show from then on.

## UX review amendments (2026-11-01)

A UX review of every screen (the owner asked, 2026-11-01) walked the solo owner's journeys on a phone and a laptop. Where this section differs from a mockup or from a section above, **this section wins**, and the screen's pull request follows it. Main, Rules and Connect mockups carry the first changes (Overview states `budget_held`, `host_slow`; Rules example state `approvers`).

### One "Waiting for you"

One definition, counted the same on the Overview, Your repositories (total, per group, per row) and the switcher's state labels. An item waits for you when only a person can move it:

- a pull request that needs people to approve, or that **can never merge as the rules stand** (it needs more people than can approve);
- a task set aside as "Needs a person or a split";
- a Setup row to do;
- a Report alert (a run far over its estimate, a budget holding starts);
- tests failing on main (what to look at).

Each item is one line with one link to where it gets fixed.

### Overview

- **The status comes from the worst item.** Order: tests failing on main; a pull request that can never merge ("1 pull request is stuck: #31 needs 2 people to approve, but only you can approve here…" with "See #31"); starts on hold (budget); GitHub not answering; other waiting items ("2 things wait for you"). **"All good" only when nothing waits for you** and tests pass on main.
- **On a phone, what needs you comes first:** status, the Waiting for you list, then the number tiles two per row (`minmax(150px, 1fr)`), then Working now and Up next.
- **Cards follow the state.** With tests failing on main: a **Broken** tile on "main branch" with "New agents wait until it's fixed."; Working now's empty text is "Agents are on hold until tests pass on main." (not "Add an agent"). One filled button per state.
- **New states:** `budget_held` ("Starts are on hold until about 14:20: the 5-hour budget for organization mergepace is used up." with "See the budget") and `host_slow` ("GitHub isn't answering. Numbers are from 14:02 (12 min ago). Mergepace tries again every minute; agents keep the tasks they hold.").
- **Task sizes only when they matter:** a task shows its size only when it's over the repository's biggest-task limit ("Over this repository's limit (500k tokens): split it on GitHub ↗"). Estimates and ranges go behind "Details".
- **A pull request Mergepace can't decide** shows "Couldn't check", with a "Not decided: …" sentence that says why and what to do, as its check does.
- **The Overview doesn't copy the Report.** At most one line per Report section, with "See the report". "Two pull requests changed the same file" lives in the Report's Files section only. A "Report" link sits beside the status. The week's numbers live on the Report: the Overview shows them as one line, "This week: N merged · Full report", and each number once. Blocks in this order: one status line (paused or not, tests on main, agents working; Pause is a small action in it, not the page's first control), what needs you (once), Working now, Up next, pull requests on their way, What happened. Switching 3/7/14 days updates in place (owner's site test, 2026-11-19, #2928).

### Report

- **Alerts lead to where the fix is.** A run far over its estimate links to "Open Agents: builder-b" (Pause is there), and says the amount in plain words ("about 1.4M tokens, over 3 times its estimate"). Token kinds and run IDs go behind "Details".
- **Each number lives in one place.** Number cards, Wasted work and suggestions don't repeat the same figure; a suggestion names the card it comes from.
- **Phone:** below 600px the agents and files tables become cards, the period choice is a select, and the downloads move to the end of the page.

### Your repositories

- Under the totals, **"Needs you"**: one linked line per Waiting-for-you item across repositories, problems first, 5 then "Show all [N]". The totals "Waiting for you" and "Tests failing on main" link to it.
- "Where the time went" and "Wasted work" move below the repositories, folded (the Report has the full version).
- A group's state is its worst repository's; its counts are the sum of its rows.
- Below 600px, repository rows become cards: name, state, waiting for you, setup.

### Rules: who can approve (owner, 2026-11-01)

- Mergepace counts the people who can approve besides whoever opens agents' pull requests (work item behind #279). For a solo owner whose agents open pull requests under their account, that's **0**.
- **The warning uses the real count, 0 included.** Whenever a number of people in question 2 or 3, or in a line under Advanced, is more than that count: "Nobody but you can approve pull requests here: agents open them under your account. "1 person" can never be met. Choose "A reviewer agent", or add a reviewer account (Agents)." With 1 or more: "Only N people can approve…" as before.
- **Default where nobody else can approve:** a repository with no saved rules (the server default, `only_docs`) uses **"A reviewer agent" for question 3** (risky files and open security alerts) while the count is 0, and "People, 1" once it's 1 or more. The Rules page says: "Risky files need a reviewer agent here, because nobody else can approve pull requests. Once someone can, they'll need 1 person." Saved rules are never changed; they get the warning. Decisions read the count at decision time, so this never loosens a saved choice.
- **Wording comes from the rules in force.** Any screen that says what a change will need (Agents' "Add the launcher file", Setup) says it from the decision for that file, never a fixed number.
- **Where tasks come from:** "How work is handed out" shows the task sources (docs/design/tasks), with the label per source; Setup's row becomes "Where tasks come from".

### Agents

- **Launchers have Pause and Remove** (owner, 2026-11-01; docs/design/launch). Remove asks first ("Remove the launcher "builder"? Its secret is deleted. [org]/[repo] stops starting agents with it."), and goes in the audit log.
- The launcher section ("Let Mergepace start your agents": role, status, last start, Test, Pause, Remove) and the Budget block (docs/design/usage) are drawn into Connect.dc.html **before build step 5** starts; until then the launch and usage designs are the spec.
- **After adding an agent, say what happens next:** "Next run: about 14:41, from its schedule. Or start it now in Claude Code." The "Not working?" tips show only once that time plus 10 minutes has passed.
- **Each prompt has its own Copy**, and each prompt names its agent ("You are builder-a"). The waiting box says which name it's waiting for.
- **Pause by a fixed identity.** An agent is its base name (a start ID after it doesn't count: `builder-a-s-7f3c` is `builder-a`), its access key or its launcher. Pausing an agent that has a launcher also stops that launcher's starts in this repository. The screen says what still runs: "A scheduled task you made yourself still wakes up and uses your plan; pause it in Claude Code too."

### Access keys

- The name comes first ("What is it for?", default "laptop-1", or the next free number), then "Make the key".
- "Cancel this key" asks first: "Cancel the key "laptop-1"? laptop-1 stops getting tasks at once."
- Agent statuses gain "Key ends in N days" (from 14 days before) and "Key ended".
- After making a key, a reload never makes another and never shows it again.

### Setup

- **A fresh install is drawn as its own state:** rows in order (installed, tests run on pull requests, where tasks come from, require the check, first agent), with **one filled button, on the first row to do**. When labels need the optional "Issues: write", that row's button is "Allow labels ↗".
- **New rows:** "Access keys" (one ends within 14 days, or has ended) and "Mergepace can start your agents" (launchers; a broken launcher's card with its reason and fix).

### When you're away (owner, 2026-11-01)

- **A status issue, opt-in:** `alerts: {issue: true}` in `.mergepace.yml` (it writes to the repository, so it's opt-in, as AGENTS.md requires). One issue per repository, "Mergepace: waiting for you", kept up to date with the Waiting-for-you list and Setup problems, closed when the list is empty, reopened when it isn't. It needs "Issues: write". Setup shows the row "Tell me on GitHub when something needs me" with how to turn it on.
- **A daily summary**, off by default, once notifiers (chat, email) exist on the integrations base: each repository's Waiting-for-you list, sent once a day at a time the owner picks.

## Rules and settings without typing (amendment, 2026-11-06)

Owner request (owner, 2026-11-06): "I feel like I don't even know how to use them and what to do", "it's the manual inputs that's bothering me", and "people still need to be able to customize the rules". Alex chose this direction from the mockups `RulesSimple.dc.html` and `RulesCustomize.dc.html` (Design canvas "Mergepace: simpler Rules and Agents pages"). Where this section and the new mockups differ from "Rules: three questions", "Decided" or `Rules.dc.html`, this section and the new mockups win. How rules decide doesn't change: the choices make the same lines (`mergerule`), and nothing ever gets looser silently.

**The rule:** a person never has to type to use Mergepace. Every value is one click, worked out from the repository, or picked from a list Mergepace builds. Typing stays possible under Advanced only.

### Rules page: one choice

- **One question, four answers** (the quick answers and the default from "Ready-made sets"; needs work item 19, which adds the new presets and the `only_docs` default): "Only people merge" (`people_approve`), "A reviewer agent checks" (`only_docs`, marked Recommended), "Agents merge small changes" (`small_changes`: "Changes up to 300 lines and 15 files merge once tests pass"), "Agents merge when tests pass" (`tests_pass`). Each answer has one sentence saying what happens and where risky files go. Words that depend on "Mergepace merges" ("then Mergepace merges it", "Fastest") come from that switch: with it off, "then an agent merges it".
- The answers are **buttons with `aria-pressed`**, not radio inputs: only activating one picks it (arrow keys never save), focus stays on it, and "Saved." is announced in a live region.
- **Server default:** while nothing is saved, the "A reviewer agent checks" card is selected, the page keeps "This repository uses the server's rules…", and pressing that card saves nothing.
- **Nobody else can approve** ("Rules: who can approve"): with 0 people who can approve, each answer's sentence says what it needs as saved ("Risky files need 1 person other than you, and nobody else can approve here yet", PR #2779), and picking an answer that needs people shows the one-person warning before saving, with "Use a reviewer agent for risky files" (saves that answer with a reviewer agent on the risky-files and security-alert lines, through the same versioned "Looser:" check as any pick) and "Add a reviewer account" (Agents). Only the server default, while nothing is saved, uses a reviewer agent for risky files on its own.
- Saved rules that match none of the four show as a fifth, selected card: "Your own rules (N rules)" with "Customize". Leaving it by picking one of the four always confirms first, listing what is removed ("Removed: …") and anything looser.
- **Saving at once, safely:** picking an answer sends the version of the rules the page was showing. The server checks admin access fresh, re-reads the saved rules and the locks from above, and works out the "Looser:" lines against what is saved now, under the repository's lock. If the version changed, nothing is saved and the page shows the current rules. If anything is looser, nothing is saved: the page shows the "Looser:" lines with "Use it" and "Cancel"; "Use it" saves only if the version is still the one it confirmed. Same or stricter saves at once ("Saved."). A double click saves once. "Restore the previous version" and "Undo the restore" are kept.
- **Locks and `.mergepace.yml`:** where merge rules are locked from above, or come from `.mergepace.yml`, the answers, the "Set for you" controls and Customize are read-only and show the "from" or "locked" marker (projects design). Under an only-stricter lock, answers looser than the level above are disabled with "Locked by {level}: only stricter". The same holds for the risky-files list, "Most agents at once" (it may only go down) and every setting in the projects design's table.
- **"What this means for your open pull requests"** replaces "Try it": every open pull request (up to 20, newest first, "Show all" after), with what would happen under the answer shown and what decided it. It decides from the facts Mergepace already holds for each open pull request (the same ones the check run and Overview use), so changing the answer reads nothing from the code host; facts older than 10 minutes are refreshed at most once per cache period, within the rate-limit rules (#573). A pull request whose facts can't be read shows "Can't check right now" and is never counted as fine. The number box moves under Advanced.
- **"Set for you"**, what Mergepace worked out from the repository, one line each:
  - Risky files: "Found N files in this repository that the risky-files list matches: sign-in, keys, merge rules, database changes, CI files…", from the cached tree (Customize, "Pickers"); a cut-short tree says "at least N". The list itself is still the server's or the repository's own.
  - Tests: the checks seen on recent pull requests (Setup's "Tests run on pull requests"); none seen: "No tests found yet: nothing merges until tests run (Setup)".
  - Labels: the task and question labels. Mergepace creates them only when the repository has opted in (`.mergepace.yml`, AGENTS.md: read-only by default) and has "Issues: write"; otherwise the row says what is missing ("Allow labels ↗", or how to opt in).
  - Pace: "Automatic: adds agents while pull requests merge within the target, slows down when they pile up", plus "Most agents at once" (a stepper).
  - Budget: "N agent starts a day", changed by picking 12, 24, 48 or 96, or a stepper (1 to 1000) under "Other", which also shows a saved value that isn't one of the four. Unset shows the server's value, marked "from the server".
  - "Mergepace merges": an on/off switch.
  - Instructions for agents: "From your AGENTS.md (or CLAUDE.md), plus Mergepace's role instructions" (docs/design/launch, "Mergepace runs the team").
  - GitHub enforcement: on or off, with one "Turn on" button (today's "Require this check"); the do-it-by-hand steps move behind "Details".
- Steppers, budget choices and switches save at once under the same version and fresh-admin check; changes that are looser (fewer starts is never looser; turning "Mergepace merges" on is) show "Looser:" first with "Use it". People without admin access see values only, with no controls.
- Link at the bottom: "Customize your rules".

### Customize: pick, don't type

- **Every saved line, in saved order, as a sentence**, all its conditions joined by "and" ("When it only changes **docs/ ▾** and is at most **300 lines ▾** → **the agent merges it ▾**"). The security-alert line is drawn like any other. The last line is "Everything else → [outcome ▾]". If "When tests fail or haven't run → nothing merges" isn't the saved first line, the page says so and lists "Moved: "Tests not passing" goes to the top" as a pending change. Reorder by dragging or with "Move up" / "Move down" buttons.
- **Conditions** any line can have (the ones `mergerule.Cond` has): files or folders it changes or only changes, size (lines, files), label, who opened it (an agent or a person), security alert open, tests. **Outcomes:** the agent merges it; 1 to 5 reviewer agents approve; 1 to 10 people approve (the one-person warning applies); nobody merges it. "Add a rule" offers the conditions as buttons; more conditions are added to a line with "+ and …".
- **Pickers** ("Folders and labels from your repository; numbers by steppers"):
  - files and folders: a checklist tree of the default branch's folders (two levels open, more on demand), plus "Any README or .md file" and the risky categories; ticking a folder stores `dir/**`. "Type a pattern" sits folded at the bottom for people who want globs. The head comes from push events (or is re-read at most every 10 minutes); the tree is read at most once per head through the code host adapter, at most 5,000 entries kept, folders first, then "and N more"; a cut-short tree says "at least N". "Set for you › Risky files" uses the same cached tree.
  - labels: the repository's labels, cached for 10 minutes.
  - sizes: steppers with the current defaults (300 lines, 15 files); reviewer agents and people: steppers.
  - The risky-files condition shows its pattern count ("risky files (21 patterns) ▾").
- **Before you save:** new work `ChangesLines(saved, now)` lists the "Looser:" lines between any two sets of lines, in Start again's sentences: changed, removed and new lines, the risky-files list, and order. A moved line is looser when a pull request it now decides first had a stricter outcome before; when unsure, it says looser. Each line shows how many open pull requests it affects (same cached facts as above). Then the Save/Discard bar (kept here, since several changes are edited at once); Save uses the same version and fresh-admin check as the one-choice page.
- Read-only for people without admin access, under locks and for `.mergepace.yml` rules ("These rules come from .mergepace.yml").

### Settings: nothing to type

Today's Settings page (`/settings`: four label names, fewest and most agents, hours to merge, starts a day, claim minutes, "Mergepace merges", instructions text) folds into the Rules page: budget, most agents, "Mergepace merges" and the rest as in "Set for you". Label names, fewest agents, hours to merge, claim minutes and the instructions text move under **Advanced: label names, claims and what agents are told** (its own section, apart from the rule lines' "Advanced"), typed, with their own Save/Discard bar; changes the designs list as looser (renaming or clearing the task or question label) show "Looser:" first. Claims of silent starts end by themselves (docs/design/launch, "Mergepace runs the team", part 3). `/settings` redirects to the Rules page (work item 17); AGENTS.md's "turn it off on its Settings page" becomes "on its Rules page" in the same change.

### Agents page

- Adding an agent is the "Add an agent" flow of docs/design/launch ("The agents you need" and "Mergepace runs the team"): where it runs → one line to copy → it connects. Nothing typed except where a vendor makes it unavoidable; that paste field and how it's read belong in the vendor's adapter Spec (`claudecode`), as a secret that is never shown again.
- The access key name ("What is it for?") is pre-filled ("laptop-1", the next free number) and can be left as is.

### Mockups and states

The mockups draw the `saved` state with this repository's tabs (Overview, Rules, Agents, Setup with its count). The screens also have, as specified above: `server_default`, `own_rules`, `looser_confirm`, `stale` (the version changed), `no_approvers`, `locked`, `yml`, `read_only`, `no_tests`, and in Customize `moved_tests_line`, `alerts_line` and Move up / Move down. Each screen's pull request draws the states it builds.

### Build order (each with tests)

1. "What this means for your open pull requests" (decide every open pull request against unsaved answers from cached facts) and "Set for you" (read-only rows).
2. The one-choice Rules page, after work item 19: the four answers as buttons, server default, no approvers, "Your own rules", versioned save at once with "Looser:" confirm, locks and `.mergepace.yml`, restore kept.
3. Pickers on the code host adapter: folder tree and labels, cached, rate-limit aware.
4. `ChangesLines`, then Customize: sentence lines, conditions and outcomes, add/remove/reorder, pickers, "Looser:" and Save/Discard.
5. Settings folded into Rules: steppers and switches, Advanced, `/settings` redirect, the AGENTS.md line.

## Lists found in each repository (amendment, 2026-11-10)

Owner request (owner, 2026-11-10): the risky-files and generated-files lists should fit each repository, not only be one list for everyone; built for launch as the one exception to the design freeze (owner, 2026-11-10). This section adds to "Rules and settings without typing"; nothing there changes except the "Set for you › Risky files" row.

**The rule:** Mergepace works out extra entries from the repository's own files and **adds** them to the lists in force. A found entry never removes or replaces an entry, so finding can only make rules stricter. Nobody has to type or confirm anything for it to work.

### What is found

Read from the default branch's tree (the same cached tree as "Pickers", at most once per head), never from a pull request's own branch, so a pull request can't change what is found for itself.

- **Ecosystem rules** (one small rule per ecosystem in `internal/match`, so a new language is one more rule, not a core change). A marker file adds that ecosystem's entries, under the marker's folder (monorepos get them per package):
  - risky: dependency files and lockfiles, migration folders (`db/migrate/`, `alembic/`, `prisma/migrations/`, `**/migrations/` as today), schema files (`schema.prisma`, `schema.rb`, `structure.sql`);
  - generated: build output and generated code for that ecosystem (`dist/`, `build/`, `target/`, `*_pb2.py`, `__generated__/`…).
- **`.gitattributes`:** paths marked `linguist-generated` (set, not `-linguist-generated`) are generated.
- **`CODEOWNERS`** (`/`, `.github/`, `docs/`, as the code host reads it): every path pattern with an owner is risky, except catch-all patterns (`*`, `**`, `/`), which would make every file risky. CODEOWNERS and `.gitattributes` are themselves risky files.
- Both files are read as facts (path patterns only); any other text in them is data and is ignored (AGENTS.md, "Safe with secrets and outside text"). At most 200 found entries per list; past that, "and N more" on screen, and the kept entries are the ones closest to the repository root.

### Where it applies

- **Risky files in force** = the list in force today (server, levels, repository, `.mergepace.yml`) **plus** the found entries. Used everywhere the risky list is used: merge rules (`@risky`), task tiers (#475), Overview and the check run.
- **Generated files** = `generated` in force plus found entries. Today only stats and replay hints read it, so it changes no rule.
- Found entries are saved per repository with the head they came from, so they survive a restart and every copy of the server uses the same ones. A new head replaces them only after its tree was read in full.
- **Fail closed:** if the tree can't be read, or was cut short, the last saved found entries stay in force; a cut-short tree may add entries but never drops any. With nothing saved yet, the list in force is used alone (never looser than before this section).
- Locks from above: found entries are added at the repository level, after the locks; a lock never stops an addition (only-stricter allows it).

### On screen

- **Rules › Set for you › Risky files** becomes: "Found N files in this repository that the risky-files list matches", then one more line, "**Also found in your repository:** dependency files (`package.json`, `go.mod`), database changes (`db/migrate/`), files with an owner in CODEOWNERS, code under docs folders (`**/docs/<pattern>`, found under a saved list) ›", folded to one line by kind, listing only entries the list in force doesn't already have; "›" opens the full list with the file each came from, where there is one ("from `CODEOWNERS`", "from `package.json`").
- **Turning one off** (admins only, under that list): "Don't treat as risky" next to an entry. It is looser, so it shows "Looser: `db/migrate/**` is no longer risky" with "Use it" and "Cancel", and is saved with the same version and fresh-admin check as every Rules save. What is turned off is kept as the repository's setting `risky_found_off` (a list of entries), shown in Customize under the risky-files condition as a read-only hint with a link to Rules; it is locked like `risky_files` by the projects design.
- Generated entries are shown in the stats "Hot files" hints only ("generated, from `.gitattributes`"); no control.
- States to draw: `found` (some entries), `none_found`, `cut_short` ("at least"), `cant_read` (last saved entries in force, "Can't read your repository right now: using what was found on {date}"), `turned_off` (an entry turned off), `locked`, `read_only`.

### Build order (each with tests)

1. Ecosystem rules, `.gitattributes` and `CODEOWNERS` readers in `internal/match`: a pure function from a tree (and those two files' contents) to found risky and generated entries, with a rule per ecosystem.
2. One shared cache of the default branch's tree for the pages and for routing (today `internal/web/pickers.go` and `internal/route/paths.go` each keep one), and saving the found entries per repository and head (store migration), fail closed as above.
3. Found entries joined into the risky and generated lists in force (`internal/levels`, `mergerule`, `route` tiers), minus `risky_found_off`.
4. Rules › Set for you line, the list with sources, "Don't treat as risky" with "Looser:", and `risky_found_off` in Customize.

## Setup in the fewest steps, and the same everywhere (amendment, 2026-11-07)

Owner request (2026-11-07): "Is the UI design for every task uniform, and does it make sure users do the minimum actions for a setup? Are we missing things to simplify ease of use and setup?" Two independent reviews (designs and mockups at 1ab20e4; the built app) found that the newer parts already take one click (RulesSimple, "Set up my team", the one setup line), but older mockups, the built screens and the guide still differ. Today a new person takes about 30 actions over about 10 pages on 3 sites to get a first merged pull request, copies one value by hand and types three (the label, the repository, the `Paths:` line). This section wins over the mockups, the earlier sections and the other designs where they differ. It applies AGENTS.md's "Built for everyone: simple, fewest steps"; nothing here loosens a rule.

(Amended 2026-11-07, docs/design/trust: a new repository starts in Watch only, so one "Turn on" step is kept on purpose, for trust.)

**Target:** from nothing to an agent working on a task in **one guided flow, about 8 clicks and 1 pasted line**, with nothing typed and no secret copied by hand.

### 1. One first run

There is one first run. It replaces Org.dc.html's first-run steps, Setup's first-run checklist (#651) and the separate "Set up my team" entry for a new project. It is the hosts design's flow (docs/design/hosts, "Make a project first, then link to it") plus two more steps:

1. **Where's the code?** As in the hosts design. Installing or connecting the host comes back to this step by itself.
2. **Where's the work?** As in the hosts design. When the host has issues, "[Host] issues with the label agent-ready" is preselected. Anything the choices need written to the repository (creating the label, later the status issue) is gathered into **one** `.mergepace.yml` change, opened on the host already filled in at the end of this step (the "Files on GitHub" pattern, AGENTS.md "Read-only by default"): one commit switches on every write the person picked, and Mergepace writes nothing before it lands.
3. **Your team.** "Set up my team" with the recommended answer already picked (docs/design/launch, "A ready-made team"), then straight into "Add agents" with everything filled in and "My computer or server" preselected (section 4). Which agent: with the plain worker, the screen doesn't ask; the one line runs `mergepace setup`, which finds the agents installed on the machine (launch, "Agent sign-in check") and picks the first supported one, asking only when there are several. With the container (nothing is installed in it yet, launch "A ready container"), the screen asks "Which agent?" as one pick, the first in the adapter list preselected. This step shows one line to copy.
4. **Check it works.** The page waits for the worker to connect ("Waiting for your computer…" → "builder-1 is connected"). If there's no task yet, it offers "Write a first task" (shown once the step 2 `.mergepace.yml` change has landed, so the label exists; until then the page says "Merge the Mergepace settings change first" with its link) (opens the host's new-issue page, already filled in with the label and a `Paths:` line picked from the repository's folders) and waits until it's taken ("builder-1 took #12"), then opens the project's Overview by itself.

Each step saves as it goes. Leaving halfway keeps what's done, and the project's Setup tab shows the one next step with the same button. "New project" later runs steps 1–3 (step 4 only when the project has no working agent).

### 2. Rules for every screen (added to "Rules that apply everywhere")

- **One filled button per page**, on the next step. Every other button is outlined. Buttons that remove or cancel something are outlined with red text, and ask first. One button shape everywhere (`a.button` and `button` look the same). No page carries its own styles.
- **Saving is the same everywhere:** a single choice saves at once (with the "Looser:" confirmation when it loosens). A form with several fields uses one Save/Discard bar at the bottom, never two Saves on one page. Levels (organization, project) follow the same pattern as a repository.
- **One name for each thing** (screens, CLI and docs):

| Use | Not |
| --- | --- |
| access key (worker key, start key: only in Details) | agent token, token, key, shared token |
| Add an agent (one agent) / Add agents (the screen) | Connect an agent, Connect your first agent |
| Require Mergepace's check | GitHub enforcement, Turn on, Make GitHub require… |
| Use the defaults | Use the server's rules |
| Waiting for you (the Setup tab shows its count: Setup (2)) | Setup 1 to do |
| Open on [host] ↗ | Open on GitHub ↗ (in core pages) |
| task source | label (unless it's the label itself) |

- **No server settings on a user's screen.** Names like `MERGEPACE_TOKEN_KEY`, `GITHUB_TOKEN`, `DATABASE_URL`, API paths and MCP tool names (`next_task`) appear only to the person who runs the server (signed in as server admin, or without sign-in). Everyone else reads "Ask whoever runs this server to turn on [plain words]". On the hosted server they show only to the signed-in logins in `MERGEPACE_SERVER_ADMINS`.
- **No links people can't use.** A link to the App owner's pages (github.com/settings/apps, deliveries) shows only to the server admin.
- **Where things live, once:** task sources live on the project's **Tasks** tab only (Rules and Setup link to it). Budgets (starts a day and usage) live on **Agents › Budget** only; Rules › "Set for you" shows the one line with a link.
- **Settled conflicts:** the hosts design wins on "Not in a project" (it's gone, and so is the nudge to group). The stats design wins on suggestions ("Suggestions that act", with Undo): screens say "never change anything by themselves" until that step is built, then switch. Reviewers are started by Mergepace, so no screen says "on its next run (every 2 hours)"; it says "A reviewer starts when tests pass".

### 3. Ask once, in the flow that needs it

Optional code host permissions (for GitHub: Issues: write for labels and the status issue, Actions: write for CI agents; each adapter lists its own) stay optional and are asked **only when a choice needs them**, never added to every install. The code host adapter decides what it can ask for. What changes is where: the first run asks inside the step that needs it (step 2 for labels, Add agents › CI for CI agents), in the same trip as that step's other host page, and comes back to the step by itself. Setup's "Allow … ↗" rows stay for anything picked later. On hosts where the App's owner sets permissions (GitHub), the server operator decides whether the App includes them; the hosted server's App keeps them optional as docs/github-app.md lists them.

### 4. Defaults that remove steps

- **Container preselected:** "My computer or server" preselects the ready container (docs/design/launch, "A ready container") whenever the server offers one, and the hosted server always does. The plain worker stays one click away. Once agents run as a separate user that can't read the keys (launch, part 4), a builder and a reviewer from one approval count as separate keys when the worker reports that separation (launch, part 4), so a solo owner needs no second machine; until then the screen keeps the launch design's "Add the reviewer from another machine" line.
- **The worker sign-in page** preselects the role from the line that opened it, and offers "Builder and reviewer" as one choice (one key per role is kept underneath: one approval makes both).
- **`mergepace login` needs no typing:** the copied line carries `--server`; with no server and no `MERGEPACE_URL`, it asks "Which Mergepace server?" instead of failing, with a default set at build time by whoever ships the binary (release builds of a hosted service set theirs; plain builds have none).
- **Usage reporting is on by default** for workers (their adapters read usage themselves). The pasted usage steps show only for routines.
- **Budgets are picked, not typed:** after the first week, Agents › Budget offers three choices worked out from the numbers ("Like last week", "A bit more", "Half"), with typing under Advanced. A pick above a saved budget is looser and shows the "Looser:" confirmation; locks from above still apply.
- **`Paths:` is picked, not typed:** wherever Mergepace writes or offers a task (first task, Mergepace's own list, "Write a first task"), a folder picker fills `Paths:`. When a task has no `Paths:`, Mergepace shows a suggested line on the task's row in Mergepace (from the files its title and body name). A person with write access accepts it there with one click; Mergepace keeps it as the task's paths and writes nothing to the repository. Outside text never sets it by itself.
- **Tracker groups** (Jira components and the like): the hosts design's mapping step is pre-filled where a group and a repository have the same name (or one contains the other). Nothing is saved until the person confirms, and only for repositories they're admin of; the rest stay unmapped (the hosts design's default).
- **CI agents in one pull request:** "Add agents › CI" opens the workflow file and the `.mergepace.yml` line on GitHub's new-file page, filled in ("Files on GitHub": Mergepace writes nothing). When both have landed on the default branch, Mergepace adds the launcher **on behalf of the admin who started the flow**: it checks again that this person is still an admin and that the merged file is the one it made; otherwise Setup shows "Add the launcher" for an admin. That admin is recorded as the person who added it. Nothing typed (Mergepace made the file, so it knows its name). The agent's own secret stays the one step only the person can do, with the exact place to paste it.
- **The status issue** ("When you're away") is turned on with a button that opens `.mergepace.yml` on the host already filled in (the "Files on GitHub" pattern), not by editing it by hand.

### 5. Notifiers

Notifiers (chat, email) get a screen: Agents › **Tell me** (organization, project and repository levels, nearest wins). "Add a place" → pick the kind (from the integrations registry, `Area: notifier`) → sign in or paste the address the vendor gives → "Send a test" → pick what to send (Waiting for you as it happens, the daily summary at a time picked from a list). One filled button per step; the secret is sealed and never shown again (docs/integrations.md).

### 6. The guide matches the build

Every user-facing doc step (and screen text) names only what's built. A step that waits on an issue says "Coming with #N". The guide's first page follows the first run above; `docs/worker.md` is listed under "Use Mergepace", not "Host or build it". A test fails when the guide names a CLI command or flag that doesn't exist.

### 7. Mockups

Until each screen's pull request redraws it, read these mockup parts as replaced by this section: Org.dc.html first-run steps; Connect.dc.html's per-platform steps (`go install`, environment variables, two pasted tasks; docs/design/launch "Add agents" replaces them); "write the two tasks" links in Org and Report; "Setup (2)" badges in RulesSimple and RulesCustomize; "GitHub enforcement" in RulesSimple; "Not in a project" and the group nudge in Menus; Levels.dc.html's three-question Rules (use RulesSimple at every level); "every 2 hours" in Main and Connect; the "This week" block in Main (one line, see Overview above); Connect.dc.html's "New key" button on Access keys (the "Make the key" form is always shown, one click fewer, #2909) and its GitHub Actions "One file, three secrets" with MERGEPACE_TOKEN (two secrets: the template signs in with the CI identity token, #259); Org.dc.html's Your repositories table also has a "Conflicts" column between "Waiting for you" and "Setup" (a number, "N+" when there may be more, "—" when unknown; #344).

### Build order (each with tests; each its own issue)

1. Shared styles and the naming sweep: one filled button per page, one button shape, outlined red for removal, no inline page styles; the names table above in screens, CLI and docs.
2. Server settings and admin-only links hidden from people who don't run the server.
3. Optional permissions asked inside the step that needs them, in the same trip, coming back by itself.
4. `mergepace login` without typing: `--server` in the copied line; otherwise the question, with the build-time default if there is one.
5. Worker sign-in page: role preselected, "Builder and reviewer" as one choice.
6. Container preselected for workers when the server offers it; `mergepace setup` picks the installed agent.
7. The one first run (steps 1–4 above). It **is** #651's first-run checklist, rewritten to these steps (build it as #651, which this replaces); it uses "Set up my team" (#869) and the hosts design's New project flow (hosts step 13).
8. `Paths:` picker and suggestions.
9. Tracker group mapping pre-filled (after hosts' tracker steps).
10. CI agents in one pull request, launcher added on merge.
11. Usage reporting on by default for workers; budgets picked from the first week.
12. Status issue turned on with a pre-filled file.
13. Notifiers screen (after the integrations base).
14. The guide matches the build, with the test.
15. Where things live once (task sources on Tasks, budgets on Agents) and the settled conflicts on screens.

## New work behind the screens (each its own issue)

1. Setup checker: a job that runs every 15 minutes, with the results stored per repository. This includes webhook health from `/app/hook/deliveries`, the time the last event arrived, and "Tests run on pull requests" (test results seen on recent pull requests; see `Setup.dc.html`, problem `no_tests`).
2. Pause and Resume per agent name: `next_task` refuses a paused agent.
3. Stored access keys: a table, last-used time, cancelling one key, and cancelling every key for one repository.
4. Undo the required check (delete Mergepace's ruleset).
5. Per-repository agent detection: branch prefixes and accounts.
6. A routing change: a task whose issue is assigned or labelled for another agent counts as taken.
7. `mergepace work`: a worker loop that asks for a task, runs the agent command, renews the task while it works, gives it back when done, and asks again.
8. "Write the two tasks": the builder and reviewer prompts for Claude Code scheduled tasks, as text.
9. Report: "times two pull requests changed the same file", and a download of the report data.
10. Install return: a Setup URL on the GitHub App that points to `/installed`, which skips the repository cache and shows the "back from GitHub" step. It also covers "waiting for the organization owner".
11. Routes: `/` shows the repository list (no jump to the last repository). Repository pages show "Mergepace was removed" when the app is uninstalled.
12. Overview: "Tests are failing on main" (tasks on hold, with a link to the run), the "pull requests on their way" list, and a "tests pass on main again" event.
13. Agent statuses: Working, Waiting for work, Quiet since…, Paused, Key cancelled. Plus a "given back (no news)" event.
14. Access keys get a name, and a "just made" state that shows the key once.
15. A password form and a sign-out that POSTs, instead of the browser's password box (password mode).
16. Jules' pull requests count as agent work. "Turn on" sends you to Setup when labels can't be managed yet.
17. The route moves in the table above, with redirects from the old routes.
18. Rules history: keep the previous saved version per repository for "Restore the previous version" and "Undo the restore", with a one-line summary of what changed.
19. Rules as three questions (see "Rules: three questions" above):
    - turning answers into lines and reading lines back into answers in `internal/mergerule`, with tests for every row of the tables above, every reading-back step, and saving "Only people merge" then reading it back as the same answers;
    - the presets `people_approve`, `small_changes`, `tests_pass` and `only_docs`, with their titles; `mergerule.PresetNames` (and `config.go`'s error message) lists only these four;
    - the old `people_only`, `low_risk` and `agents_green` still accepted by `Preset()` and `config.go`, resolving with the tests line first and the current risky-files list, with tests that each one is the same as or stricter than before;
    - frozen copies of the pre-2026-10-31 sets (with the old 21-pattern list) for the "older rules" sentence, with tests that it's recognised with the frozen list and with the current default list;
    - "Start again": the "Looser" lines for changed outcomes and for removed lines (tested with a removed "Nobody merges it" line), and "Nothing gets looser." only when there are none;
    - `mergerule.Default()` becomes `only_docs`;
    - the risky-files list (`mergerule.Sensitive`) also covers other test and build systems (`.circleci/**`, `**/.gitlab-ci.yml`, `.gitlab/**`, `**/Jenkinsfile`, `.buildkite/**`, `**/azure-pipelines.yml`, `**/bitbucket-pipelines.yml`, `.travis.yml`, `.drone.yml`, `.woodpecker/**`) and other agents' instruction files (`**/.clinerules`, `**/.roo/**`, `**/.aider*`, `**/.continue/**`, `**/.amazonq/**`, `**/.junie/**`); since then it also covers dependency files and lockfiles, submodules and package sources, files that run code (Makefiles, Git hooks, `.devcontainer`), containers and deploy files, environment files, more agent instruction files (`.windsurf/`, `.kiro/`, `.gemini/`, `AGENT.md`) and code under docs folders: `mergerule.Sensitive` is the full list;
    - the error messages, including patterns `path.Match` can't read;
    - `docs/merge-rules.md` updated to match (presets, names, default, the risky-files list).

20. Where the time goes and what to change: new events, daily numbers kept 90 days, computed in the background, per-agent numbers and the suggestion rules. Design and its own build order: [`../stats/README.md`](../stats/README.md). The screens below don't wait for it: they ship with today's numbers, and each stats section is added when its backend step lands. Grouping by project needs the projects design (PR #71).
21. Projects and settings at every level (server, organization, project, repository), with locks and "only stricter". Design and its own build order: [`../projects/README.md`](../projects/README.md). The repository's Rules and Agents screens get the "from" and "locked" markers when that work lands.
22. Usage: collect, measure, estimate, budget (amendment, 2026-10-31): usage reports from agents, usage per task, pull request and agent, estimates on tasks, budgets and limits the dispatcher obeys, alerts, and "Download everything". Design and its own build order: [`../usage/README.md`](../usage/README.md). Report, Your repositories and the Overview mockups are amended; the Agents screen's Budget block is described in that note until its board is drawn.

## Build order

Changed 2026-10-31 (owner: "I would like us to be able to optimize things"): Your repositories and Report move up to right after Setup, so the owner sees where time and runs go early. They ship with today's numbers; the stats design ([`../stats/README.md`](../stats/README.md)) adds each of its sections when that section's backend step lands.

1. Shared layout: header, tabs, menus, sign-in and the styles above.
2. Setup, with the checker. Every row has a problem card and a fix (see the "problem" example state).
3. Your repositories and first run, with today's numbers; then what to change and where the time went as the stats steps land (stats step 17), and grouping by project after the projects design's storage and API steps (work item 21).
4. Report, with today's sections; then what to change, where the time went, wasted work and agents as the stats steps land (stats step 18).
5. Agents: the flows for each platform, Pause and Resume, then access keys.
6. Overview, including its states.
7. Rules: the three questions and Try it first, then Advanced (work item 19).
8. Organization and project pages with their tabs, the switcher with organizations and projects, and the linked "from" and "locked" markers on Rules and Agents (work item 21, with the projects design's "Getting around"). The organization headings and project links on Your repositories ship with step 3's grouping by project.

Each screen's pull request matches its mockup's layout, order, wording and states. If a screen has to differ, the pull request says why.

## Layout (amendment, 2026-11-20)

Owner, 2026-11-20, after a day of audits (Rules, every page, a deep test, a 12-persona review and a check of all open issues). **Where this file or another design says otherwise, this section wins.** It has two parts: **Launch** (today's four tabs, polished) and **After launch** (three tabs, #3009). **Owner, 2026-11-20 (later the same day): both parts ship for launch.** Build the four-tab part first (it is the base the three-tab pages reuse), then move to the three tabs before 30 Nov; where they differ, the three-tab part wins once its page ships. Mockups: [`mockups/launch-2026-11/`](mockups/launch-2026-11/) and [`mockups/after-launch/`](mockups/after-launch/), one set of live numbers across every file.

### Patterns for every page
1. The page opens with one card that answers its question in plain words. The answer is built from **Needs you**: while anything needs you, it says "N things need you", never "Yes" or "All good".
2. One filled button per page, never an off-site link. On Today (Overview at launch) it is the first Needs-you action. On every other page it is the page's main action (Agents/Team: Add an agent; Setup: the next step), and Needs-you actions there are outlined.
3. **Needs you** is one list (what + one action; "Not now" hides an item for a day). A **looser change** is a Needs-you item for every admin, with **Keep it** and **Undo** and no "Not now"; it clears for each admin when that admin presses one of them. The bell shows the same open items and counts only those.
4. Rows: what + state (symbol and word, never colour alone) + one action.
5. **One home per setting.** Other pages link to it with a deep link that opens the section and fold that holds it.
6. Folds at the bottom show their current value in their summary line.
7. No internal IDs, start IDs, launcher IDs, tool names or API paths on screen (server admins excepted); local time everywhere.
8. 44 px targets; skip link; real buttons for actions; named radio groups (fieldset + legend); `:focus-visible`; footer: Help · Status · Privacy · Terms · time zone; Help and Report a problem in the avatar menu.

### Saving (one model)
- Every control saves at once. A change that **lowers** what agents may do saves and shows **"Saved: X → Y · Undo"**. Two small forms are the exceptions, each with one Save that follows the rules below: the **usage budget** and **Change a connection**.
- A change that lets more through asks first with an inline **"Looser:"** card listing *every* line, limit or outcome that gets looser (never only the strictest one: see #3060), with "Use it" and "Keep N". Nothing is saved until "Use it".
- **Undo** and **Restore** go through the same path: an undo that loosens asks "Looser:" too.
- **Advanced rules** (Customize) is the one editor: changes collect, and Save lists every looser change before it saves.
- A "Looser:" card for a mode lists every step between the current mode and the picked one (from Watch only to "take tasks and merge": agents get tasks and are started; Mergepace's check starts holding people's merges to the rules; Mergepace and agents may merge what the rules allow).
- What counts as looser: a higher limit; a mode that does more; a merge outcome that needs less; removing a rule line, a budget or a lock; "only tell me" for a budget; more files that need no tests; a team preset that adds roles (planner, improver); a connection whose approvals now count as another reviewer; **Resume** (Pause everything, or a connection), where the card lists what will merge and start. Stop using, Remove and Delete ask first and list what stops.
- Folds in "More" sections hold settings that follow these same rules; nothing in them saves differently.
- Every saved change of rules, mode, limits and connections records who, when and before → after. Rules shows **Recent changes** (with Restore); Today (after launch) shows **Since you were last here**; a looser change also shows in every admin's Needs you (#3089).

### Words
| Was | Now |
|---|---|
| launcher | connection; the section is "How agents start" ("starter" clashes with the starter rule) |
| claim · Paths | task held · files |
| Free (task) · Open (state) | Ready · Needs you |
| Small / Medium / Large (sizes) | Low / Normal / High / Custom |
| Agents at once | Most agents at once (and Fewest agents at once) |
| the agent merges it | the builder merges it |
| Full · Hand out work · Watch only | Agents take tasks and merge · Agents take tasks, people merge · Watch only (trust §1 meaning unchanged: in "people merge", Mergepace's check still holds people's merges to the rules; in Watch only it holds nothing) |
| Only people merge (merge rule) | Only people approve (a merge rule, not a mode) |
| rules for agents · house rules | instructions for agents |
| make a reviewer key and give it to your launcher | Pick another account for Reviewer · strong (#3091) |

The Words table applies at launch too. Host and agent names in the mockups (GitHub, Claude Code, claude.ai) are examples: on screen they come from the code host adapter ("[host]") and the launcher Specs.

### Presets (what each choice sets)
| Size (How much) | Most agents at once | Reviewers at once | Agent starts a day |
|---|---|---|---|
| Low (was Small) | 2 | 1 | 10 |
| Normal (was Medium; the default) | 8 | 2 | 24 |
| High (was Large) | 20 | 3 | 200 |
| Custom | your numbers | | |

| Who works here | Roles started | Planner | Improver |
|---|---|---|---|
| Just me | builders | off | off |
| Small team | builders, reviewers, planner | asks questions | off |
| Full team | builders, reviewers, planner, improver | writes tasks | every 6 hours |

(Sizes from `internal/settings/usage.go`; roles from `internal/team/team.go`.) **Who works here sets roles only.** Who may merge has one home, Rules (and Set up step 3); today's team presets also set merge answers (`team.go`), and that part goes in #3066 (launch), so the launch Agents picker sets roles only too. Picking a preset shows every value it changes first, and asks "Looser:" for anything that adds work (more roles, a planner that writes tasks, an improver). Fewest agents at once can never be above Most: a size that lowers Most lowers Fewest with it, and the preview says so.

### Launch (today's four tabs)
- **Agents › How much agents may do** is the one home for limits (#2996): size Low / Normal / High / Custom (table above); Fewest and Most agents at once, Reviewers at once, Agent starts a day (typed or −/+, one unit, range from the server), the usage budget (one small form: start from Like last week / A bit more / Half / my own number; amount; each day/week/month; when it's reached: hold new starts / only tell me; a preview of when it runs out; Save and Remove, both asking "Looser:" when looser; more budgets per the usage design under "More budgets"), and **More limits** (merges an hour, planner and improver starts a day, longest run, review rounds, quiet hours, how long a task is held). Each row shows "Set here", "From server" or "From project X" and its default. Raising, "only tell me" and removing a budget ask "Looser:". Rules shows a one-line card ("10 at once · 2 reviewers · 1,000 agent starts a day · Change on Agents"); Overview's banner and notifications deep-link to `#how-much`.
- **Rules** keeps today's merge choice cards (the after-launch "Change who may merge" screen comes later), and the mode picker uses the new words and asks "Looser:" before a mode that does more. Planner and improver move to **Agents › More** (with their current value) and the daily digest to **Account**. Recent changes on Rules shows who, when, before → after and a Restore on each.
- **Rules** opens with **What's on now**: "Always: nothing merges while tests fail" (marked From server · locked) and the lines under "When tests pass:", a line nobody can meet flagged "Can't be met now · Fix it" (#2999). Rule lines are edited only in Customize.
- **Rules** shows **Principles** below What's on now (docs/design/projects, "Principles: rules that are checked", owner 2026-11-21).
- **Overview**, **Agents**, **Setup**, **Your repositories**, **Report**, **Notifications** follow the patterns above (#3051): Overview's answer from Needs you; Agents' filled button is Add an agent at the top; Setup's second-reviewer row uses #3091's fix; the Report lists each suggestion once with "Open the setting".

### After launch (three tabs: Today · Team · Rules)
- **Today** (was Overview + the Report's summary + actionable notifications): status from Needs you → Needs you → Since you were last here → Working now · Up next (with "Why isn't a task or PR moving? Find") · Pull requests on their way (Follow) → This week (4 numbers; tokens per merged PR with "from N of M runs") → More (what happened, decisions Mergepace made, agents seen). **Pause everything…** says what it stops (merging too; running agents stop at their next step; the fix for main is held unless a person merges it) with trust §4's Until choices (I resume it, 1 hour, tonight, tomorrow morning, a date), defaulting to **"I resume it"**. States: normal, main broken (merging stopped, the fix), paused (who, until, Resume), all clear, Watch only (what it would have done), no agent, budget reached, quiet hours, host slow, read-only.
- **Team** (was Agents): answer + **Add an agent** → Needs you → **How much agents may do** (as at launch) → **Who works here** (Just me / Small team / Full team / Custom, each with what it means; roles only, adding work asks "Looser:") → Agents by role (Stop this run, Pause) → **How agents start** (each connection: Test, Pause/Resume, **Change**: roles, tier, runs as, token, Remove asking first) → More (planner and improver, access keys, usage reports, older agents).
- **Add an agent**: Claude Code in the cloud in 4 steps (connector status with Copy; Copy the prompt + open claude.ai; Fire URL + token, runs as, roles from Who works here, tier; **Save and test** with 4 results: Testing…, Connected, "Test failed: Claude Code refused the Fire URL or token", "No call-back after 5 min: check the prompt and the connector"). About 13 clicks, **3 pastes** (the floor: the routines API can't create routines), 2 sites. Other ways: chat app (connector address, `claude mcp add` line, the sentence to tell the agent, "Connected as <login>"), a computer (one line, Approve here), CI (a pull request with the workflow + 2 named secrets), webhook (URL, roles, secret shown once, automatic test). The tiles, steps, copy text and test results come from the launcher Specs: the shared `Spec` (internal/integration) gains a generic `Steps` field (each step: title, what to copy or paste, the field it fills, the result texts), so a new kind is a new adapter, not a new screen.
- **Rules** (merge safety only): What's on now → Change who may merge (a preview listing every looser line and the effect on open pull requests) · Advanced rules · Try it → your open pull requests → **What Mergepace does** (the three choices above; looser ones ask first) → **Merge safety** (other-person approval, trusted reviewers, when a merge breaks main, agent checks, only known agents, GitHub requires Mergepace's check, admins may merge past it, security alerts) → **Principles** (docs/design/projects, "Principles: rules that are checked", 2026-11-21) → Recent changes → More (task labels, which files a task holds, instructions for agents, merge conflicts, docs tasks and release notes, status issue, tests on pull requests, where tasks come from, shared notifications, Stop using).
- **Set up**: a one-time flow of 9 steps (connect a repository, turn tasks on, who may merge, who works here, connect your agents, write a first task, usage reports, a second reviewer account, what Mergepace does), each with its state and one action; "Not now" on optional ones. Step 9 starts on **Watch only** (trust §1's default for a new repository); picking more shows the "Looser:" lines before Finish setup. It leaves the tabs when done (reachable from the avatar menu); anything that breaks later shows in Today › Needs you.
- **Full report**: a page from Today › This week; each number once, from one function, named with its window; Download stays off until the report is ready.
- **All repositories**: only with several repositories (with one, it opens directly); slowest first, search, filters, pages of 25; grouped by project, with a "Not in a project" group; columns Needs you, Working, Time to merge, Biggest wait, Tokens per merged PR (with coverage).
- **Organization and project pages**: tabs Projects · Rules · How much; each value says what repositories below may do ("anything", "only stricter", "locked").
- **Account**: sign out per device, connected agent apps (Disconnect), email choices (Needs-you items / a daily digest / nothing); shared chat notifications live in Rules › More.
- Phone versions of Today, Team, Rules and Set up keep the same order; the answer card and its button are in the first screen.

### Agent-facing text
Text agents read (MCP answers, prompts, wait reasons) names pages and controls with these names. When a page or control moves, the same pull request changes that text (e.g. `route/needsperson.go`, `web/mcp.go`, `dispatch/run.go`, `prompts/*.txt`).

### What this replaces
In this file: "Screens" and "the same four tabs" (after launch), "Decided › Files on GitHub" (a button opens a pull request instead), "UX review amendments › One 'Waiting for you'" (now Needs you), "› Overview", "› Your repositories", "› Agents", "› Access keys", "› Setup", "Rules and settings without typing" ("Set for you" goes: limits to How much, labels and instructions to Rules › More), "Lists found… › On screen" (Risky files is edited in Advanced rules), "Setup in the fewest steps" §1, §2 (where things live), §4 (budget picks live in How much; GitHub new-file pages become pull requests), §5 (notifiers: Account and Rules › More), §7, and "New work…" item 18 (Recent changes with Restore on each change). The older mockups stay for history; the two new folders win.

### Build order
All launch (owner, 2026-11-20). First: #2996, #3051, #285, #3089, #3091, #3086 (and the "Design check (20 Nov)" comments on each issue). Then #3009, page by page (Today, Team, Rules, Set up, then the rest), with the agent-facing text in the same pull requests. The "After launch" heading below names the part, not the timing.

## Simple by default (amendment, 2026-12-18)

Owner, 2026-12-18: [`docs/design/simple/README.md`](../simple/README.md) makes every page show one question with the rest under one Advanced fold, shows levels only when they apply, makes one Needs-you set for every count, turns Set up into three steps (the 9 checks become the Checklist), and lets one agent connection serve every role and size. **Where this file says otherwise, that design wins** (including "Layout (amendment, 2026-11-20)" › Set up, Team, Rules and the organization tabs).
