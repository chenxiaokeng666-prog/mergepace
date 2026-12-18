---
week: 2026-11-16
kind: Mergepace now
---
- **New kinds of test files no longer loosen "Tests with code" on their own.** Mergepace keeps the code and test files it first found in your repository. A new kind of code file counts at once; a new kind of test file (say `*.spec.js` files appear) doesn't count as tests until an admin accepts it, and the check's line says why. Restarts and other server copies keep the same ones.
