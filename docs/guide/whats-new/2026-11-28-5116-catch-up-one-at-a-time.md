---
week: 2026-11-23
kind: Mergepace now
---
- **Approved pull requests that are behind main are brought up to date one at a time.** The first in line is updated and its tests run again; the others show "Next to merge after #N" until it merges, so main does not move under several of them at once. Each one is still tested on main as it is when its turn comes. A real merge conflict is still fixed right away, and nothing about what may merge has changed.
