---
week: 2026-11-30
kind: Mergepace now
---
- **Removing the GitHub App from one GitHub organization or account unlinks only that one from your organization.** Its repositories stop being served and leave your projects; the organization's other accounts, projects and launchers keep working, and the audit says when and why it was unlinked.
- **On the hosted server, an organization's repositories count together against its limit, and its secrets share one key.** All the GitHub organizations and accounts linked to it count toward one repositories limit, and deleting the organization makes its secrets unreadable at once. Each person can make up to 5 organizations; whoever runs a server can change that with `org_limits.orgs_per_account`.
