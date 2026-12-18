# How to read the Report

Open **Full report** from **Today › This week**, or **Report** on the
repository. Every detail is in [The Report in detail](../reference/report-in-detail.md).

From the top:

- **This week in one line**: how many pull requests merged, how long they
  usually took, and the biggest wait.
- **Period**: 3, 7, 14 or 30 days. The whole page follows it.
- **What to change**: suggestions, problems first. Each has **Why this?**
  and one link to the setting. Small, safe ones Mergepace makes itself,
  with **Undo** for 7 days. It needs 5 agent pull requests in the period.
  When tasks wait on one task, the suggestion follows the **After:** lines
  to the first thing nobody can take and names that, with the same choices
  as **Needs you**. A suggestion to require Mergepace's check says it
  can't be done here when your code host's plan doesn't allow it.
- **Numbers**: merged, time to merge, reviews, test runs cancelled, and
  tokens per merged pull request. Time to merge leaves out hours when
  nothing could merge (everything paused, or merging held after a bad
  merge). "Updated" under them is when they were worked out.
- **More** (folded):
  - **Where the time went**: what pull requests waited for.
  - **Wasted work**: runs that did nothing, tasks given back, cancelled
    test runs, merges that broke main.
  - **Usage**: tokens used, by agent tier, and what Mergepace prevented.
  - **Agents**: one row per agent.
  - **Tests on main**: passing or failing, day by day. Its total is the
    same as on Today and in the weekly digest.
  - **Files changed by several pull requests**: files worth splitting.
  - **Everything that happened**: the full list, filterable. **Changes and
    actions** goes back 400 days.
  - **GitHub calls**: calls used this hour against GitHub's limit.
- **Download (JSON)**: the same numbers as a file.

Few pull requests yet? A note says so: the numbers are right, just not yet
useful.

Next: [Troubleshooting](../troubleshooting.md).
