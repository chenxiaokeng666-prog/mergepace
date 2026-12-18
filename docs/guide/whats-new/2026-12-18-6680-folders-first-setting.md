---
week: 2026-12-14
kind: You can now
---
- **Turn off "folders with nothing open first".** Mergepace hands out tasks in folders with no open agent pull request first, so work goes where nothing queues for merging. It is on unless you change it. To hand out tasks in their plain order instead, untick **Folders with nothing open first** on the Rules tab, under **How work is handed out**; turning it off lists the "Looser:" line first. For every repository at once, set `routing.folders_first: false` in the server's `.mergepace.yml`.
