---
week: 2026-11-16
kind: Mergepace now
---
- **Keeps host names in `outbound.allow` away from cloud metadata.** On a server whose own file lists a host name in `outbound.allow`, Mergepace no longer calls it when the name points to a link-local address (`169.254.0.0/16`, `fe80::/10`) or a cloud metadata address (`169.254.169.254`, `fd00:ec2::254`), so a changed DNS answer can't reach the server's cloud credentials. To call one of those on purpose, list its address or range in `outbound.allow`.
