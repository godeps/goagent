# Native GoPI integration (v1.2)

GoAgent integrates the released GoPI v1.0.0 Go SDK. The `gopi`
registry driver is distinct from the existing `pi` external RPC driver.
It does not spawn the GoPI CLI or load its default home, skills, tools or
credentials. No filesystem access or shell execution is granted implicitly.

## Two API entrypoints

- `driver/gopi`: native Config, Request, Runner, Result, Tool, Checkpoints and
  durable Store aliases. `RunSteps` accepts an application-owned durable
  checkpoint implementation without copying model/tool records. `RunLocal`
  uses the upstream GoPI transient SQLite store; it is not restart-recoverable.
  An executor error is an uncertain outcome, not a completed receipt.
- `driver/interactive/gopi`: GoAgent Agent/AgentSession API using GoPI's native
  conversation, task, fenced lease, checkpoint and receipt implementation.
  It supports text turns, session identity/resume, explicit message-ID
  idempotency, provisional streaming, logical transcript token usage,
  optional approval, steering at model step boundaries, and cancellation.

```go
registry := all.NewRegistry()
agent, err := registry.Create("gopi", map[string]any{
    "options": interactivegopi.Options{
        Scope: "trusted-tenant-and-workspace",
        Binding: "authorized-model-and-grants-revision",
        Config: nativegopi.Config{
            Model: nativegopi.ModelConfig{
                Name: configuredModel,
                API: nativegopi.OpenAI,
                BaseURL: authorizedEndpoint,
                APIKey: hostCredential,
            },
            Stream: true,
        },
    },
})
if err != nil { return err }
defer agent.Stop()
result, err := interactive.RunTurn(ctx, agent, interactive.TurnRequest{
    MessageID: requestID,
    Prompt: userPrompt,
}, nil, nil)
```

The registry expects typed trusted Options under the single `options` key.
To persist across Agent/process restart, provide a GoPI Store created via
`nativegopi.NewStore(ctx, db, "sqlite")` or `"postgres"` and a non-nil
Authorize callback. An omitted Store is explicitly in-memory and lives only
until Agent.Stop. Store/database lifecycle remains host-owned when supplied.
Scope, non-secret immutable Binding, current grant catalog, and explicit
authorization must match on resume. Bind the model, credential identity,
system configuration and current grants in the host's Binding; never reuse
a binding for changed authorization. Authorize must cover historical message
disclosure and current model admission. Hosts serialize cross-process
conversation writers; GoPI task leases protect checkpoint mutations. ListSessions
lists authorized identities observed by this Agent instance, not all tenants
or all persisted conversations.

For durable operation recovery, use a stable caller-supplied message ID. On
uncertain outcomes, new input is rejected. Explicitly send the same ID and
same input after reconciliation; saved model steps and receipts are reused,
and unresolved effects require host-supplied lookup-only ReconcileTool /
ReconcileModel functions. A blank message ID generates a UUID, reported in
the terminal metadata, but a host needing crash recovery must assign its own
ID before dispatch. No automatic resubmission or new-thread fallback.

Tool catalog and executor are injected by the authorized host. Every dispatch
checks the advertised tool and current catalog; grant changes invalidate the
session binding. Optional RequireApproval emits a one-shot approval ID; an
updated input is not accepted. Tool outcomes are emitted only after GoPI
observes a committed receipt. Provisional text cannot establish success.
The terminal event follows native task/result commit. Cancellation stops
cooperative I/O and leaves unresolved effects blocked, not falsely cancelled
or successful. The adapter does not own remote reconciliation, distributed
tenant authentication, billing, sandboxing, or process supervision.
Usage totals include checkpoint replay; reported_steps is coverage, not
a billable-charge count. The native conversation ID is not an LLM-provider
thread ID. The v1.2 text profile originally rejected images, files and autonomous goals;
v1.3 adds explicitly configured profiles described below. External callbacks must honor context cancellation.

## Hobby boundary

Hobby should depend directly on GoAgent's `driver/gopi` package, not implement
a second GoPI runner/checkpoint conversion layer. The existing GoPI checkpoint
wire representation and model-bound version remain unchanged. Hobby keeps
its business checkpoint owner, which coordinates Temporal one-dispatch
activities, tenant/job leases, approval and async receipts, per-model budget
and disclosure permits, revocable memory dependencies and atomic business
updates. The standalone GoPI SQL store is reusable for independent sessions;
it cannot replace Hobby's transaction-bound ledger without a verified
migration of those business invariants and existing operation IDs. Do not
add a second state owner or blindly replay unfinished jobs.

## Validation

The tests exercise real GoPI Go API and local HTTP fixtures: SQLite file
reopen, cross-scope/binding rejection, duplicate message ID, unknown-effect
reconciliation, approval denial/reuse, steering, grant revocation, cancellation,
and streaming terminal. The GoPI Store supports PostgreSQL; actual PostgreSQL
and commercial model tests require explicitly configured authorized fixtures.
Neither a local HTTP fixture nor an OS-native build certifies a model account.

## Images, files and SDK-managed goals (v1.3)

The native GoPI message accepts PNG/JPEG bytes when the host explicitly sets
Model.ImageEnabled; text models reject image attachments before inference.
The native provider adapter sends image parts, not an image filename or a
placeholder. UTF-8 text, Markdown, CSV, JSON, XML and YAML attachments are
passed as labelled document data with filename, media type and SHA-256.
Other binary formats require a host-authorized deterministic FileExtractor.
No implicit filesystem read or URL fetch occurs. Limits are eight attachments,
20 MiB aggregate raw bytes, 24 million pixels per image and 256 KiB aggregate
extracted text. Invalid or oversized data is rejected rather than truncated.

The optional interactive.GoalController is enabled by MaxGoalRounds (1–16).
StartGoal receives an explicit stable goal ID, objective, round budget and
optional attachments. The adapter runs each round with native GoPI tasks,
approval and steering. Each round has a stable input ID and stores the
objective and round number in the native conversation. Continue and complete
reports must be strict JSON. An invalid report fails; reaching the round
budget without completion emits an error. Completion is a model report,
not independent external verification. All goal events are autonomous.
ResumeGoalSession attaches without starting work; ResumeGoal explicitly
replays the last committed round and advances only if a continue report
requires it. New ordinary input is refused while a goal has an unresolved
round or pending continuation. Cancellation preserves unresolved effects
for reconciliation. It does not claim a provider-native /goal capability.

The existing RunTurn API remains for one finite turn, not autonomous goal
streams. Hosts wanting autonomous execution must use GoalController and
consume its events. Images/file payloads are part of the immutable turn
input; changing them under a previously used message ID is rejected.

Use the native multimodal/goal fixture tests and an explicit authorized
commercial model fixture to verify real provider behavior. Binary document
extraction, vision capability and model-account authorization depend on the
selected host/model profile; they must be tested independently.

### Real-model acceptance

Prefer the authorized Spar API on test host. Check its actual loaded model and
capabilities before running the fixture. On 2026-12-12 the local endpoint was
"$MODEL_ENDPOINT" with "$MODEL_ID" and 8192 context tokens.

The updated keyless fixture requires the GoPI keyless header fix
([GoPI PR #17](https://github.com/godeps/gopi/pull/17)) to be published and
pinned in GoAgent. An isolated local module override was used only for
candidate validation; released GoAgent v1.3.0 still pins GoPI v1.0.0.

```sh
GOAGENT_GOPI_LIVE=1 \
GOAGENT_GOPI_LIVE_KEYLESS=1 \
GOAGENT_GOPI_LIVE_ENDPOINT="$MODEL_ENDPOINT" \
GOAGENT_GOPI_LIVE_MODEL="$MODEL_ID" \
GOAGENT_GOPI_LIVE_REQUEST_PARAMETERS='{"temperature":0,"chat_template_kwargs":{"enable_thinking":false}}' \
go test ./driver/interactive/gopi -run '^TestLiveNativeGoPI$' -v -count=1
```

Candidate evidence: real Spar file identifier and native replay passed
(4.075s); two-round goal passed; total package 12.581s. Spar reported local
authentication and no image-input capability. Vision was deliberately not
run. The released SDK's initial test with a dummy bearer token failed HTTP
401; the candidate fixes keyless configuration, not Spar authentication.
No Hobby configuration, credentials or deployment was changed.

For a commercial endpoint use an operator-authorized dedicated private key
file through GOAGENT_GOPI_LIVE_KEY_FILE; enable GOAGENT_GOPI_LIVE_VISION=1
only for an explicitly authorized vision model. Never copy unrelated service
or CLI credentials into this fixture. The test performs a random file
identifier assertion, exact native replay, a vision assertion when enabled,
and a bounded two-round goal. A text model never stands in for vision
acceptance. Record real model identity and exact test result separately.
