# How often Setup is checked

Mergepace keeps each repository's Setup checklist up to date by itself. How often it looks follows what the repository is doing, so a quiet repository costs you almost none of your GitHub API calls:

| The repository is | Setup is checked |
| --- | --- |
| busy (agents working, pull requests open, or something happened in the last 10 minutes) | every 15 minutes |
| quiet for under an hour | every 30 minutes |
| quiet for 1 to 6 hours | every hour |
| quiet for longer | every 3 hours |
| quiet for a week (no event, agent call or visit to its page) | not checked |

Besides that schedule, Mergepace checks a repository's Setup again when something Setup shows changes: the Mergepace app is installed or changed, a label is made or removed, a branch rule or ruleset is saved, the app's webhook is changed, or you save the repository's settings. Many changes in a row make one check, and a repository is checked this way at most once a minute. When you open the Setup page and its rows are older than 5 minutes, Mergepace checks once more; fresh rows are not read again.

The merge queue row's question of whether Mergepace's check gets the queue's events isn't asked per repository or per check: it is one read for the whole server, saved, and read again only when GitHub says an install of the app accepted new permissions, or when the queue's event arrives while the saved answer is No ([Merge queue](merge-queue.md#what-setup-checks)). It shows as "app events" on Report › GitHub calls.

The pull request and merge conflict rows reuse what Mergepace already read for its merge checks while that is less than 10 minutes old, so they cost no GitHub calls then. Otherwise they are read from GitHub as before.

A new event, agent call or visit to the repository's page starts it again. **Check again** on the Setup page always reads that repository right away.

These reads show as "setup checks" on Report › GitHub calls, and they pause first when your GitHub limit runs low.
