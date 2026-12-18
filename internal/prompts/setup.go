package prompts

import "text/template"

var setup = template.Must(template.ParseFS(files, "setup.txt", "shared.txt"))

// SetupRule is the rule of the start a person's press of the button on
// Setup makes: an improver start that suggests settings.
const SetupRule = "setup"

// Setup is the task text for the setup run of repo ("owner/name"): an
// improver start whose rule is SetupRule. It proposes settings and a first
// draft of the agent rules, and changes nothing itself.
func Setup(repo string) string { return render(setup, "setup.txt", data{Repo: repo}) }

// Improving is the text for an improver start with this rule: the setup
// run's for SetupRule, the usual improver's for any other.
func Improving(repo, rule string) string {
	if rule == SetupRule {
		return Setup(repo)
	}
	return Improver(repo)
}
