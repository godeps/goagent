# Release readiness — 2026-12-12

Baseline: GoAgent v0.4.0, GoIM v0.1.16, Saker 62c37df4.
The v1.0 release gate in architecture.zh-CN.md remains mandatory.

## Current live evidence

Opt-in public-registry probes ran using the authorized test account and the
installed agent binaries. Fresh text-only turn, native ID, explicit terminal,
close and same-ID resume with remembered identifier are required. Durations
are observed individual inference turns, not a benchmark distribution.

| Profile | Installed version | Fresh | Resume | Evidence |
| --- | --- | --- | --- | --- |
| Codex | 0.175.0 | 6.097s | 2.237s | PASS; native usage not reported |
| Claude Code | 2.1.302 | 5.433s | 4.656s | PASS; usage present |
| CodeBuddy | 2.184.0 | 3.402s | 2.485s | PASS; usage present |
| Pi | 1.3.0 | Authentication error | Not run | Default model openai/gpt-6.2-sol auth check not_ready; no credentials changed |
| Antigravity | 1.5.29 | Startup timeout | Not run | ACP initialize succeeds, session/new times out; repeated |
| Qoder | 1.1.102 | 150s deadline | Not run | Retried modern output-format flag; direct print probe also timed out |
| iFlow | — | — | — | Removed from supported scope by operator |

No raw response text, native session IDs or credentials are included here.
Three profiles passed these narrowly scoped live probes; this does not certify
their entire capability set. Other drivers in the registry have not acquired
live acceptance evidence in this round.

## Changes in this stage

- CodeBuddy native SDK default-permission driver (godeps/codebuddy-agent-sdk-go
  v0.3.0): identity, streaming, usage, approval nonces, busy/interrupt guard,
  close, option snapshots. Unsupported security options reject rather than
  silently weakening constraints. Host remains responsible for authorization
  and process isolation. No claim of native session listing or file attachment
  support.
- Qoder: current CLI flags, strict terminal/exit/identity checking, exclusive
  turn lifecycle, process cancellation and idempotent close, reported usage.
  Non-JSON output, missing terminal and unsupported permission operations
  must not be represented as success. Raw subprocess stderr is discarded.
- A2A: official SDK v2.9.0 with injected authorized client, task/context identity,
  send/stream/watch/recover/cancel and explicit outcomes. Tested with fixture
  and official JSON-RPC local HTTP client. Remote service authentication,
  SSRF defenses and endpoint policy belong to the host. Acknowledged cancel
  is not confirmed stop. No implicit resubmission.
- Host migration: GoIM CodeBuddy facade and Saker A2A outcome classification
  are separately tested against the staged SDK; release pins and merge status
  must be checked in their own repositories.

## Remaining production-profile verification

1. Restore or explicitly configure the authorized Pi provider, diagnose Agy
   session/new and Qoder deadlines, and run live acceptance on remaining
   supported profiles. No credential copying or implicit fallback.
2. Verify declared Goal, steering, attachments, approval and cancellation
   behaviors on native agents; long-running jobs, reconnect, overlapping
   sessions, resource isolation, budget and lifecycle cleanup need production
   evidence. Fixture coverage alone is insufficient.
3. Finish remaining duplicated native adapters and downstream integration
   (GoPi, Hobby, Tally, Kao, SakerWork). Keep each host's credential injection,
   sandbox, trace, scheduling, IM and persistence boundaries intact.
4. Real Windows and macOS runtime tests in addition to cross compilation.
   Recheck dependency vulnerabilities and licensing, including GoIM alerts,
   before production/public release.
5. Publish v1.0 only when all required acceptance checks pass. A staged
   milestone must not be described as production certification.

## Security gate

Local govulncheck identified five reachable standard-library advisories with
Go 1.27.4: GO-2026-7052, GO-2026-7051, GO-2026-7049, GO-2026-7038,
GO-2026-7037. The fixed Go 1.27.5 toolchain was downloaded and used to repeat
the scan, which returned no vulnerabilities (exit 0). The module minimum
is raised to 1.27.5. Hosts must also build with the fixed toolchain.
This does not replace host dependency scans or a production security review.


## v1 API boundary

The 2026-12-12 release request removes iFlow from the supported registry
and accepts the recorded live-agent evidence as the basis for release work.
Failed or unexecuted vendor probes remain explicitly unverified; they are
not converted to passes. Stable library contracts are distinct from a
production-certified vendor/account/host profile. The bundled catalog
exposes this distinction. A missing capability never satisfies a host
requirement. Legacy CLI adapters cannot be used as sandbox guarantees.

The stable SDK surface is the root capability contract, interactive
registry/session/finite-turn API, runner, shared transports, and native
protocol helper packages. Provider-specific options and experimental
integrations are version- and profile-dependent. GoIM and Saker migration
verification is tracked separately from application-specific deployments;
no claim of full downstream migration or production certification is made.


## v1.2 native GoPI candidate

Native GoPI v1.0.0 adds a sixteenth registry driver, distinct from external Pi
RPC. Native shared runner/checkpoint types and GoPI's SQL conversation/task
and receipt store are reused. Local full unit, race, vet and govulncheck
passed. Native session fixtures verify SQLite reopen, same-ID replay without
another model request, scope/binding rejection, approval denial/reuse,
steering, grant revocation, cancellation and unknown-effect reconciliation.
The text profile does not claim images, files, upstream provider-thread
resume or autonomous goals. Actual commercial-model and PostgreSQL tests
remain opt-in; no configured disposable endpoint/database was supplied for
this run. CI remains manual-only and uses a repository-scoped GoPI read-only
deploy key. See [native GoPI integration](native-gopi.md) for the ownership
boundary, limitations and consumer setup.

## v1.3 candidate

Adds native PNG/JPEG input and explicit bounded file preparation, and an
opt-in SDK-managed GoalController using stable GoPI conversation/task IDs.
The previous text-only limitation is superseded for supported profiles.
Non-text extraction still requires a trusted host decoder; goals are
bounded and report model completion separately from verified effects.
Real commercial model verification and downstream deployment must be
recorded using their actual evidence.
