// Package guide holds the user guide's pages, embedded at build time so
// the server shows them at /docs (internal/web). It lives here because Go
// can only embed files at or below a package's own folder; only the guide's
// Markdown is embedded, so nothing else under docs/ can be served.
//
// The "What's new" page (/docs/whats-new) is built from the files in
// whats-new/, one per entry, so that two changes never edit the same file
// (#1925): weeks newest first, "You can now" before "Mergepace now", the
// newest file first within each.
//
// whats-new/README.md is the page's title and introduction. Every other
// file there is <YYYY-MM-DD>-<issue>-<short-name>.md, e.g.
// 2026-11-14-1925-pause-one-agent.md:
//
//	---
//	week: 2026-11-09
//	kind: You can now
//	---
//	- **Pause one agent**: … See [How to pause one agent](../how-to/pause-one-agent.md).
//
// week is the Monday of the change's week (another day counts as its
// week), kind is "You can now" or "Mergepace now", and the rest is the
// entry: one list item, or several. The front matter has exactly these
// two keys, once each. Links are relative to the whats-new folder, as on
// the code host. A file whose front matter can't be read is left off the
// page, and a test fails for it.
package guide

import "embed"

// Files are the guide's Markdown pages (*.md, how-to/*.md and
// reference/*.md) and the What's new entries (whats-new/*.md).
//
//go:embed *.md how-to/*.md reference/*.md whats-new/*.md
var Files embed.FS
