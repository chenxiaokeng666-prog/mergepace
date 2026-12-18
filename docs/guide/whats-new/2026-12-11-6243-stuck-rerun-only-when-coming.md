---
week: 2026-12-07
kind: Mergepace now
---
- **Stuck only says "Mergepace runs it again once." while that can still happen.** Mergepace re-runs a stopped CI run right when the code host says it stopped. If the run stopped long ago (for example before you turned on `rerun_stopped_on_pulls`), Stuck now says "Run it again." and shows the **Run again** fix instead of promising a re-run that won't come. Nothing to set up.
