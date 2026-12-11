# GoAgent

A Go SDK for connecting applications to agent runtimes. It consolidates
reusable code from GoIM and Saker while keeping host authorization, policy,
storage, scheduling and IM integration outside the SDK.

**Status:** staged migration, not a v1.0 production-certified SDK.

| Package | Responsibility |
| --- | --- |
| `goagent` | Capability negotiation and cancellable event-channel consumption |
| `interactive` | Persistent bidirectional agent/session and optional control contracts |
| `runner` | Supervised native Codex and Claude Code turns (extracted from GoIM) |
| `driver/codex` | Shared native App Server thread/turn helpers |
| `driver/claude` | Shared Claude SDK message consumption and query entrypoint |
| `driver/a2a` | Explicitly authorized native A2A task lifecycle and event streaming |
| `transport/*` | Shared stdio, ACP and JSONL transports |
| `driver/interactive/*` | Sixteen interactive agent drivers and explicit registry |

Read [architecture and migration plan](docs/architecture.zh-CN.md) for scope,
security, dependency direction, acceptance gates, and remaining migrations.

## Interactive drivers

The explicit registry in `driver/interactive/all` contains ACP, Antigravity,
Claude Code, CodeBuddy, Codex, Copilot, Cursor, Devin, Gemini, iFlow, Kimi, OpenCode,
Pi, Qoder, Reasonix and tmux. The host supplies trusted constructor options,
workspace authorization and provider configuration. Claude Code accepts an
optional `host_system_prompt`; GoAgent does not inject GoIM instructions itself.

Opt-in native provider tests in the Codex and Claude Code packages take
`CC_RUN_PROVIDER_INTEGRATION=1` and `GOAGENT_PROVIDER_FIXTURE`, an explicit
local JSON object with fields Name, WorkDir, CodexHome and Providers (the
provider configuration contract). Never commit fixtures containing credentials.
The Codex CLI-only probe uses `CC_CODEX_INTEGRATION_BIN` and a local HTTP fixture;
it is not a commercial model acceptance test.

## Install

Go 1.27.4 or newer. This is a private module; configure your authorized
GitHub credentials and `GOPRIVATE=github.com/godeps/goagent`.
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
