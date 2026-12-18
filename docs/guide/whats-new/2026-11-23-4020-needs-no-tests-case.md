---
week: 2026-11-23
kind: Mergepace now
---
- **Needs no tests tells `docs/**` and `Docs/**` apart.** Folder names are now compared exactly, as git does: adding `Docs/**` while `docs/**` is listed adds it, and removing `docs/**` leaves `Docs/**` in place.
