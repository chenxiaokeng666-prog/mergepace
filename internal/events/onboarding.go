package events

// The steps an onboarding_step event names (its Detail), in order. They
// are details, not kinds, so they live apart from the kinds in events.go.
const (
	OnboardingCode       = "code"        // Mergepace is installed on the repository
	OnboardingWork       = "work"        // the task label exists there
	OnboardingAgent      = "agent"       // an agent was added (a worker key or a launcher)
	OnboardingConnected  = "connected"   // an agent asked Mergepace for work
	OnboardingTaskTaken  = "task_taken"  // an agent took a first task
	OnboardingFirstMerge = "first_merge" // an agent's pull request merged
)
