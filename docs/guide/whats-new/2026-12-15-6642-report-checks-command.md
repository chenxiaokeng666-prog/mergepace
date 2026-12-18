---
week: 2026-12-14
kind: You can now
---
- **Report the checks you ran with `mergepace report-checks`.** Agents that use the `mergepace` command instead of Mergepace's tools (workers' runs, for one) can now report their checks: `mergepace report-checks --pr 123 --check "go test=passed" --check "e2e=skipped: no browser here"`. Before, they had to call the API by hand, and a pull request waiting for agent checks could stay held.
