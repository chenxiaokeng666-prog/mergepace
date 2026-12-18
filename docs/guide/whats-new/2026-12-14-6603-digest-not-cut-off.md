---
week: 2026-12-14
kind: Mergepace now
---
- **The daily digest no longer gets lost when settings are saved near send time.** On servers driven by requests, a digest could start sending in the small slice of background work after a page loads, get cut off after about 200 ms, and count as that day's (failed) digest. While the every-minute tick runs, Mergepace now leaves the send to the tick, which has time to finish.
