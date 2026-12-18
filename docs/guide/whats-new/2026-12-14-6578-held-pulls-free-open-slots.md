---
week: 2026-12-14
kind: Mergepace now
---
- **A pull request waiting for a person no longer blocks new work.** When Mergepace stops fixing a pull request (the builder never called in, or the requested changes weren't made), it used to keep taking one of the open pull request slots, so new tasks waited for hours with agents free. Such a pull request now waits for a person like one set aside: it stays on Stuck, and a free slot lets new work start.
