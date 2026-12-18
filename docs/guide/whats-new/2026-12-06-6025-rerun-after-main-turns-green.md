---
week: 2026-11-30
kind: Mergepace now
---
- **Tests that failed while main was broken run again by themselves.** When main passes again, Mergepace merges the default branch into each agent pull request whose tests failed while main was failing, so they run on a working main without an agent or a person asking. It happens once per commit, for at most three pull requests at a time, and only where **Update branches** is on. Today and the Report say "Ran #N's tests again: they failed while main was broken". See [Troubleshooting](../troubleshooting.md#ran-again-after-main).
