package interactive

// GoalRequest starts a bounded autonomous objective. ID is chosen and retained
// by the host before dispatch; it must be stable across recovery. MaxRounds is
// the maximum number of assistant turns, independently of native tool steps.
type GoalRequest struct {
	ID        string
	Objective string
	MaxRounds int
	Images    []ImageAttachment
	Files     []FileAttachment
}

// GoalController is an optional SDK-managed autonomous goal surface. It is
// distinct from a provider-native /goal command. Hosts must consume autonomous
// events, enforce authorization and budgets, and explicitly resume a saved ID.
// Ordinary RunTurn must never consume this event stream.
type GoalController interface {
	AgentGoalSession
	StartGoal(GoalRequest) error
	ResumeGoal(string) error
}
