---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now fills in its own address in the usage report steps.** On Setup, "Agents report their usage" names this Mergepace server (not GitHub) for the allowed domain and the network secret, and the settings snippet you copy already sets `MERGEPACE_URL`, so the hook knows where to send. Option B has its own snippet, so there's nothing to set by hand. When no report has arrived, **Test** looks at your repository and says which step is missing.
