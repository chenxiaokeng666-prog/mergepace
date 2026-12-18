---
week: 2026-11-16
kind: Mergepace now
---
- **A runaway run stops even without a budget.** With settings at levels in use, no usage budget and no "most usage per run" set for a role, a run of that role now stops (`run_limit`) once it uses 5 times what that role and tier's runs usually use (the median of their last 500 finished runs that reported). It starts once 10 such runs have reported, and is off before. A limit you set, or turn off, still decides, and so does a budget.
