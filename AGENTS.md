# GoAgent engineering guide

GoAgent is the host-neutral Agent integration SDK. Keep a single owner for each
runtime, protocol, storage invariant and authorization decision. Use an existing
published implementation before introducing another implementation.

## Module responsibilities and dependencies

| Module | Responsibility | Explicit boundaries |
| --- | --- | --- |
| Root goagent | Capabilities and stream contracts | No product accounts, billing or application storage |
| interactive | Agent/session registry, finite turns, events and optional goal controller | Hosts select models, workspace scope, credentials and policy |
| driver/gopi | GoPI v1 native request, runner, message, tool, checkpoint and store aliases; bounded attachment preparation | Reuse godeps/gopi, do not copy its model loop or SQL ledger |
| driver/interactive/gopi | Native GoPI conversation/task adaptation, approvals, events, autonomous bounded goal rounds | No subprocess, implicit shell tools, implicit credentials or independent task database |
| driver/interactive/pi | External Pi RPC integration | Distinct from GoPI |
| driver/codex, driver/claude, driver/interactive | Provider protocol/CLI adaptation | Reuse released native SDKs; never infer terminal success from EOF |
| driver/a2a | Official A2A SDK adaptation | Hosts authorize remote endpoints and tenant identity |
| transport/acp, jsonl, stdio | Protocol negotiation, bounded framing and subprocess I/O | Hosts own isolation, allowed environment and authorization |
| runner | Supervised finite process execution | Do not substitute a different agent or model silently |
| GoPI (godeps/gopi) | Native model providers, agent loop, tool steps, steering, SQLite/PostgreSQL durable tasks, receipts and conversations | Must never import GoAgent or Hobby |
| GoIM | IM delivery, remote pairing, protocol and gateway policy | Consume GoAgent drivers; do not duplicate native adapter logic |
| Saker | Agent execution host, kernel, scheduler and workspace policy | Consume released GoAgent and GoIM |
| Hobby | Product UX, accounts, memory, grants, model admission, business transactions and Temporal | Consume GoAgent driver/gopi; retain transaction-bound business Checkpoints, not a second native runtime |
| Tally | Evaluation, sandbox, original transcripts and quality judgment | Use shared native protocol helpers without surrendering isolation or source evidence |
| SakerWork | Desktop/mobile client and application integration | Reuse Saker's published host SDK |
| Kao | Workflow design and execution application | Integrate released runtime interfaces when required, no dependency for a prototype |

Dependency direction: Hobby / Saker / GoIM / Tally -> GoAgent -> GoPI and
provider protocol SDKs. GoPI does not depend on host applications. The
interactive all registry explicitly lists bundled drivers; applications that
only need one driver should import that driver. Private module consumers need
authorized repository read access. Do not use local replace directives in
released code or commit credentials.

## Invariants

- Stable request, session and operation IDs; replay committed receipts and
  reconcile ambiguous effects, never blindly repeat an external write.
- Separate model-reported completion from independently verified effects.
  Autonomous goals have explicit round budgets, require a stable goal ID and
  use GoPI's existing conversation/task ledger. Resume only on host request.
- Attachments are supplied by value, bounded, validated and treated as user
  data. Vision is explicit per model. Non-text document extraction is a
  host-provided authorized decoder; never resolve a user filename as a path.
- Host authorization, model admission and grant revocation are checked before
  use and on recovery. A capability declaration does not grant access.
- Preserve native checkpoint format when upgrading hosts. Do not run two
  owners for the same durable task or duplicate business transaction tables.
- Fix generic provider/runtime defects upstream in GoPI or the owning SDK;
  publish immutable releases before upgrading dependents.

## Local inference policy (test host)

Reuse the existing Spar API for real local inference. Check its current model
and capabilities before testing. Never provision, download models for, start,
restart, or enable a separate local inference service, llama.cpp server,
model sidecar, or socket-activated proxy without explicit user approval.
Do not recreate or reactivate the retired Hobby model units or ports
reserved for those units. Do not modify or restart Spar or unrelated shared models.
Use configured commercial providers when appropriate; in-process mock
fixtures remain permitted. If Spar is unavailable, unsupported, or the
client cannot use its configured authentication, record the blocker instead
of launching a replacement server.

## Verification and release

GitHub Actions is manual-only (workflow_dispatch). Before merge run full
Go unit/race/vet/govulncheck and manually dispatch the Linux, Windows and
macOS CI jobs. Exercise real native persistence, authorization, cancellation
and terminal outcomes. For commercial-model tests use explicit authorized
test fixtures, bounded requests and no raw credentials in output. Distinguish
fixture tests, real model tests, native OS tests, host regression, release and
deployment. Record remaining limitations and never claim unrun tests passed.
