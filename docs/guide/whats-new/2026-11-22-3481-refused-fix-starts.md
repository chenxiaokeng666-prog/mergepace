---
week: 2026-11-16
kind: Mergepace now
---
- **Tries a review's fix again once the files are free.** A builder started to fix a review that couldn't take the work, because another open pull request held a file it needed or main was broken, no longer uses up one of the review's two tries. The repository page says what it waits for ("Waiting for #N: it holds … that #M's fix needs", or "Waiting for main to go green"), and a builder starts on its own once that pull request merges or closes, or main is green again.
