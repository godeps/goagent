# Protocol dependency audit — 2026-12-12

The following pins were checked against Go module releases and upstream
default-branch commits. To meet the requested latest-source protocol upgrade,
ACP and A2A are pinned to exact upstream commits newer than the published
stable tags. These are Go pseudo-versions, not claims of released v0.21.0 or
v2.10.0. Upgrade the pins again only after compatibility review.

| Integration | Prior | Selected | Reason |
| --- | --- | --- | --- |
| Coder ACP Go SDK | v0.20.0 | v0.20.1-0.20261124145003-35272678141a | Latest upstream main; generated schema 1.34.1 (was 1.32.0); new strict decoding, request/notification budgets, concurrency and cancellation fixes |
| Official A2A Go SDK v2 | v2.9.0 | v2.9.1-0.20261207153336-1f826801fc88 | Latest upstream main; tenant propagation, streaming/suspended task and cancellation fixes |
| Codex Go SDK | v0.5.1-0.20261111040705-1924a3524a76 | unchanged | Existing pin newer than latest module release v0.5.0 and inspected default branch; do not downgrade |
| Claude Agent Go SDK | v0.3.8-0.20261110165047-2ec71aa46674 | unchanged | Existing pin newer than latest module release v0.3.7 and inspected default branch |
| CodeBuddy Agent Go SDK | v0.3.0 | unchanged | Latest module release and inspected default branch |

The ACP wire protocol number remains 1. Typed ACP and the generic and
Antigravity compatibility handshakes use the same upstream version constant,
and reject unsupported negotiated versions. The vendor compatibility layers
are not fully replaced by the typed SDK; they still preserve provider-specific
events and extensions. Upstream ACP's latest unreleased schema has stricter
required-field decoding and unsigned integer types. Consumers using the
upstream types directly must recompile and check their conversions.

Qoder, Pi, OpenCode, Gemini, Kimi, Cursor, Copilot, Devin, Reasonix and tmux
use their existing CLI/API/transport integrations. They are not dependencies
on separately versioned protocol SDK modules in GoAgent. The Qoder SDK is
used by Saker rather than this module; no unused dependency is introduced.
The local stdio and JSONL transports are maintained in GoAgent itself.
No host CLI binaries, login configuration or production deployments change.

Upstream references:
- https://github.com/coder/acp-go-sdk/commit/35272678141a7533a7dc58977ee419ceceb6af3b
- https://github.com/coder/acp-go-sdk/blob/35272678141a7533a7dc58977ee419ceceb6af3b/MIGRATION_v0.21.md
- https://github.com/a2aproject/a2a-go/commit/1f826801fc882c45a65dc83cc4f0e1253dfb8206

CI retains its existing verification jobs, triggered only by workflow_dispatch.
