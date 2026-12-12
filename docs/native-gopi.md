# Native GoPI integration (v1.2)

GoAgent integrates the released private GoPI v1.0.0 Go SDK. The `gopi`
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
thread ID. Images, files and autonomous goals are explicitly unsupported
by this text profile. External callbacks must honor context cancellation.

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
