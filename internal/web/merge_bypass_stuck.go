package web

// bypassStuckMove is the change recorded when GitHub kept an admin bypass
// wider than "pull requests only" and Mergepace couldn't take it out
// (#4723): admins can push to the default branch directly too. It uses the
// admin bypass's own name, so its notice leads to the code host's rules
// page, where the bypass is removed (hostUndoLink), and the line says so in
// plain words.
var bypassStuckMove = settingMove{name: adminBypassName,
	was: "no", now: "yes, and GitHub kept it wider than pull requests: admins can also push to the default branch directly. To stop that, on GitHub open Settings → Rules → Rulesets → \"" + CheckName + "\" and remove the Repository admin bypass",
	looser: true}

// recordBypassStuck records bypassStuckMove as a looser change by who, so
// every admin gets the "Looser:" notice and Recent changes shows it.
func (s *Server) recordBypassStuck(repo, who string) {
	s.addSettingChanged(repo, pagePauseBy(who), []settingMove{bypassStuckMove}, true)
}
