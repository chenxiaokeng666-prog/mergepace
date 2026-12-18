package route

import "github.com/mergepace/mergepace/internal/plaintext"

// PlainTextRule is what to tell someone whose text PlainText refused.
const PlainTextRule = "Task names can't hold invisible or control characters; type the name again."

// PlainText reports whether s has no control characters, no format
// characters (zero-width and direction marks), no line or paragraph
// separators and no invisible fillers (plaintext.Plain). Accents, spaces
// and emoji pass. An empty string is plain; callers check for empty
// themselves.
func PlainText(s string) bool { return plaintext.Plain(s) }
