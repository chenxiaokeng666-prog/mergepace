package settings

import "github.com/mergepace/mergepace/internal/config"

// FoldersFirstLooser says what gets looser when routing.folders_first goes
// from on to off (#6680): pull requests may then queue in one folder while
// another stands idle. Turning it on is never looser. Nil when nothing gets
// looser.
func FoldersFirstLooser(was, now config.Config) []string {
	if was.FoldersFirstOn() && !now.FoldersFirstOn() {
		return []string{"Looser: Mergepace no longer hands out tasks in folders with nothing open first, so pull requests may queue behind each other in one folder."}
	}
	return nil
}
