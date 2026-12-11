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
| `driver/interactive/*` | Ten relocated interactive agent drivers and explicit registry |

Read [architecture and migration plan](docs/architecture.zh-CN.md) for scope,
security, dependency direction, acceptance gates, and remaining migrations.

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
