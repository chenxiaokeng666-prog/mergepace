---
week: 2026-11-16
kind: You can now
---
- **Set and lock Agent starts a day, Reviewers at once and Starting agents paused for a whole organization or project.** Admins set them with the levels API (`/api/v1/levels/settings/start_budget`, `review_parallel` and `starts_paused`; the organization page's **How much** tab comes later), and every repository below follows them unless it sets its own. Locked, repositories can't change them; with "only stricter" they can only lower the numbers or pause. A repository can always pause its own starts, and a pause set above can only be resumed where it was set.
