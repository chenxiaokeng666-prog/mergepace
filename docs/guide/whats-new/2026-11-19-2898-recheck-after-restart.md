---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now finishes checking your pull requests again after a rules change, even if the server restarts.** When the rules change, Mergepace marks pull requests "The rules changed, checking again" and checks each one again. If the server restarted (a deploy) before it got through them, a person's pull request could stay on that message until something new happened on it; now another copy picks up the rest within a few minutes. Deleting an organization's data also holds and checks its repositories' pull requests again at once, so none keeps a "may merge" decided under the removed settings.
