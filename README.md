# GoAgent

A Go SDK for connecting applications to agent runtimes. It consolidates
reusable code from GoIM and Saker while keeping host authorization, policy,
storage, scheduling and IM integration outside the SDK.

**Release scope:** GoAgent v1 API is a host-neutral integration SDK. Individual vendor integrations have distinct evidence and capabilities; a stable API is not blanket production certification for all external CLIs or downstream applications.

| Package | Responsibility |
| --- | --- |
| `goagent` | Capability negotiation and cancellable event-channel consumption |
| `interactive` | Persistent bidirectional agent/session and optional control contracts |
| `runner` | Supervised native Codex and Claude Code turns (extracted from GoIM) |
| `driver/codex` | Shared native App Server thread/turn helpers |
| `driver/claude` | Shared Claude SDK message consumption and query entrypoint |
| `driver/a2a` | Explicitly authorized native A2A task lifecycle and event streaming |
| `transport/*` | Shared stdio, ACP and JSONL transports |
| `driver/gopi` | In-process GoPI runner and native checkpoint/store contracts |
| `driver/interactive/*` | Sixteen interactive agent drivers and explicit registry |

Read [architecture and migration plan](docs/architecture.zh-CN.md) for scope,
security, dependency direction, acceptance gates, and remaining migrations.

## Interactive drivers

The explicit registry in `driver/interactive/all` contains ACP, Antigravity,
Claude Code, CodeBuddy, Codex, Copilot, Cursor, Devin, Gemini, GoPI, Kimi, OpenCode,
Pi, Qoder, Reasonix and tmux. The host supplies trusted constructor options,
workspace authorization and provider configuration. Claude Code accepts an
optional `host_system_prompt`; GoAgent does not inject GoIM instructions itself.

Opt-in native provider tests in the Codex and Claude Code packages take
`CC_RUN_PROVIDER_INTEGRATION=1` and `GOAGENT_PROVIDER_FIXTURE`, an explicit
local JSON object with fields Name, WorkDir, CodexHome and Providers (the
provider configuration contract). Never commit fixtures containing credentials.
The Codex CLI-only probe uses `CC_CODEX_INTEGRATION_BIN` and a local HTTP fixture;
it is not a commercial model acceptance test.

The new `gopi` driver embeds GoPI v1.0.1 directly, and is distinct from the
external `pi` RPC driver. Use [native GoPI integration](docs/native-gopi.md)
for typed configuration, persistent sessions, checkpoint ownership, images/files and bounded autonomous goals.
GoPI is private; consumers of this adapter and the all registry must have
authorized read access to both GoAgent and GoPI.

## Finite turns and native sessions

Use `interactive.RunTurn` when a host wants a finite, owned native turn.
It requires an explicit successful terminal result and session identity,
denies unspecified approvals, rejects reused approval IDs and closes the
session on every exit. It never retries an uncertain submission. For
persistent native goals, steering and autonomous events use the lower-level
`AgentSession` API. Host permissions, budgets, authentication, sandboxing
and descendant-process supervision remain host responsibilities.

```go
registry := all.NewRegistry()
agent, err := registry.Create("codex", map[string]any{
    "cmd": "codex", "work_dir": authorizedWorkspace,
    "backend": "app_server", "mode": "suggest",
})
if err != nil { return err }
defer agent.Stop()

result, err := interactive.RunTurn(ctx, agent, interactive.TurnRequest{
    Prompt: "Reply with a short summary.",
}, nil, nil)
if err != nil || result.State != interactive.TurnCompleted {
    // Reconcile an uncertain submission before any retry.
    return fmt.Errorf("agent turn: %v (state %s)", err, result.State)
}
```

`all.Catalog()` distinguishes live text/resume evidence from protocol tests.
It is not a dynamic account-readiness check. Use `RequireCapabilities` to
reject missing runtime contracts. iFlow is no longer bundled.

The supervised finite-task `runner` and [GoAgent Connect](connect/README.md)
can run native Codex, Claude Code and CodeBuddy tasks. CodeBuddy uses ACP by default (`codebuddy --acp`), supports streaming, strict session continuation, one-time approval and cancellation with explicit terminal results. The supervised runner accepts additional locally configured ACP programs through `Executor.ACP`, never remote-supplied commands. The vendor SDK remains explicit via `CodeBuddyBackend: "native"` or interactive `backend: "native"`. Native and ACP finite-run session IDs are not interchangeable; the ACP prefix prevents accidental continuation through a different backend. CodeBuddy live steering and session sharing are not advertised. See [ACP execution](docs/acp-execution.md).

## Install

Go 1.27.5 or newer is required.
The host chooses the working directory, environment, process-tree supervision,
and approval callback. The SDK does not download or silently substitute agents.

## Test

```sh
go test ./...
go test -race ./...
go vet ./...
```

The native protocol fixture tests launch synthetic child processes. They
exercise the actual SDK transports but do not contact commercial models.

## Live acceptance

Use the actual operator-authorized account, HOME and CLI PATH. Real inference
is opt-in, uses a disposable workspace and text-only two-turn probes, and may
consume model quota. The probe requires a native session ID and explicit
successful terminal event, then closes and resumes the same session.

```sh
GOAGENT_LIVE_AGENTS=codex,claudecode,codebuddy go test ./acceptance -run '^TestLiveSessions$' -v -count=1 -parallel 3 -timeout 8m
```

See [release readiness](docs/release-readiness.md) for the current evidence,
unsupported features, and the remaining v1.0 gates. A fixture pass is not
equivalent to live provider or production acceptance.

### CI and protocol dependency policy

GitHub Actions is manual-only (`workflow_dispatch`). Run **SDK CI** from
the Actions page when validation is needed; pushes and pull requests do not
start checks automatically. The Linux unit/race/vet/security and native
Windows/macOS jobs remain enabled.

The protocol dependency audit is recorded in
[docs/protocol-dependencies.md](docs/protocol-dependencies.md). SDK module
versions, generated schema versions and negotiated wire protocol versions
are distinct. The vendor-specific ACP compatibility adapters still retain
their extension handling.

## Remote sessions

Use remote.ShareSession with an explicitly authorized Link and a host-filtered
stream of public events. The owner keeps reading the original Events channel.
Shares are read-only by default and expire within 24 hours. Detaching a proxy
never closes its local thread. runner.WithSteering accepts single-use input
for the exact active native Codex turn. See remote/session_test.go for the
embedding boundary. Registration and transport are optional host components.

The optional [connect module](connect/README.md) provides outbound device registration, a reusable runtime and the goagent connect command for Kao.
