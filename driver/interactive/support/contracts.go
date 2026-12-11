package support

import (
	"context"
	"github.com/godeps/goagent/interactive"
)

type EventType = interactive.EventType
type ImageAttachment = interactive.ImageAttachment
type FileAttachment = interactive.FileAttachment
type ModelSwitch = interactive.ModelSwitch
type UserQuestion = interactive.UserQuestion
type UserQuestionOption = interactive.UserQuestionOption
type Event = interactive.Event
type HistoryEntry = interactive.HistoryEntry
type AgentSessionInfo = interactive.AgentSessionInfo
type Agent = interactive.Agent
type AgentSession = interactive.AgentSession
type PermissionResult = interactive.PermissionResult
type UserInputSteerer = interactive.UserInputSteerer
type ToolAuthorizer = interactive.ToolAuthorizer
type HistoryProvider = interactive.HistoryProvider
type ProviderConfig = interactive.ProviderConfig
type ProviderSwitcher = interactive.ProviderSwitcher
type MemoryFileProvider = interactive.MemoryFileProvider
type ModelSwitcher = interactive.ModelSwitcher
type ReasoningEffortSwitcher = interactive.ReasoningEffortSwitcher
type ModelOption = interactive.ModelOption
type UsageReporter = interactive.UsageReporter
type UsageReport = interactive.UsageReport
type UsageBucket = interactive.UsageBucket
type UsageWindow = interactive.UsageWindow
type UsageCredits = interactive.UsageCredits
type ContextUsageReporter = interactive.ContextUsageReporter
type UsageSourceReporter = interactive.UsageSourceReporter
type ContextUsage = interactive.ContextUsage
type ContextCompressor = interactive.ContextCompressor
type AgentSessionCanceller = interactive.AgentSessionCanceller
type AgentNativeGoalForwarder = interactive.AgentNativeGoalForwarder
type AgentNativeGoalSession = interactive.AgentNativeGoalSession
type AgentGoalSession = interactive.AgentGoalSession
type GoalSessionIdentity = interactive.GoalSessionIdentity
type AgentGoalIdentityProvider = interactive.AgentGoalIdentityProvider
type AgentGoalResumer = interactive.AgentGoalResumer
type CommandProvider = interactive.CommandProvider
type SkillProvider = interactive.SkillProvider
type SessionDeleter = interactive.SessionDeleter
type SessionTitleProvider = interactive.SessionTitleProvider
type WorkDirSwitcher = interactive.WorkDirSwitcher
type AgentOptsProvider = interactive.AgentOptsProvider
type ModeSwitcher = interactive.ModeSwitcher
type WorkspaceAgentOptionSnapshotter = interactive.WorkspaceAgentOptionSnapshotter
type LiveModeSwitcher = interactive.LiveModeSwitcher
type PermissionModeInfo = interactive.PermissionModeInfo

const EventText = interactive.EventText
const EventHookRejected = interactive.EventHookRejected
const EventToolUse = interactive.EventToolUse
const EventToolResult = interactive.EventToolResult
const EventResult = interactive.EventResult
const EventError = interactive.EventError
const EventPermissionRequest = interactive.EventPermissionRequest
const EventUserInputRequest = interactive.EventUserInputRequest
const EventThinking = interactive.EventThinking
const EventModelSwitch = interactive.EventModelSwitch
const EventGoalStatus = interactive.EventGoalStatus

var ErrAgentTurnBusy = interactive.ErrAgentTurnBusy
var ErrNativeGoalUnavailable = interactive.ErrNativeGoalUnavailable
var ErrAgentTurnReleaseReset = interactive.ErrAgentTurnReleaseReset

const ContinueSession = "__continue__"

type SkillCatalogProvider interface {
	ListSkills(context.Context) ([]*Skill, error)
}
type StartupWarner interface{ StartupWarning() string }
type AgentDoctorInfo interface {
	CLIBinaryName() string  // e.g. "claude", "codex"
	CLIDisplayName() string // e.g. "Claude", "Codex" (for display in doctor output)
}

type SessionIDValidator interface {
	ValidateSessionID(ctx context.Context, sessionID string) bool
}
