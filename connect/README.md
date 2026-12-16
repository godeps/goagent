# GoAgent Connect

A device initiates outbound requests to an authorized host. No inbound device
listener is required. This optional Go module combines the GoIM remote protocol
with GoAgent drivers. The parent module has no dependency on this connector.

## Install and register

Build from this directory using a Go toolchain with access to the private
modules. Both the standalone Kao client and the library work on Linux, macOS and Windows.

```sh
CGO_ENABLED=0 go build -o goagent ./cmd/goagent
./goagent connect register --server https://kao.example.com --account kao \
  --name macmini --agents codex --workspace dev=/absolute/dedicated/path --consent
./goagent connect start --server https://kao.example.com --account kao
```

Install the selected native programs and log in on the device first. The
default driver is Codex. Select `--agents codebuddy` for CodeBuddy, or a comma-separated list such as `--agents codex,claude,codebuddy`. CodeBuddy supports supervised finite turns, ACP session continuation, tool approvals, cancellation and Kao file exchange. Steering and live sharing remain Codex-only.
Create a pairing in the Kao project Agents page and type the code at the
terminal prompt. Pairing creates one persistent identity for this service and
account. The operator then grants the project an explicit agent and workspace.
Never share a code, credential or journal. Use TLS in production. The
`--allow-http` flag only permits a local loopback development service.

The client starts one finite turn at a time. The device profile contains a
credential, a private journal and the mapping from logical to native session IDs.
The default location is under the user configuration directory in
`goagent/connect`. Use a separate private `--data-dir` consistently to enroll
another device on the same machine. Repeating an interrupted registration
reuses the original enrollment record. A revoked profile cannot register a new
identity in place.

A working directory limits the files transferred by this connector. It does
not isolate the operating system. Use a dedicated OS user and workspace.
Native agents use local provider authentication, local policies and local
tools. Treat granting an account control of such an agent as a privileged
operation. Each canvas attempt gets a fresh directory. The client retains the
directory after execution so the device operator can inspect and remove it.

## Share a session

In an idle device profile stop the polling command and start the console.

```sh
./goagent connect share --server https://kao.example.com --account kao \
  --alias dev --link PROJECT_GRANT_ID --duration 30m
```

A share is read-only unless started with `--control`. It lasts one hour by
default and at most 24 hours. The console can resume a locally bound logical
`--session` on Codex. The device owner can type `/unshare` to detach, `/share`
to issue a fresh grant or `/quit` to end the console. The console denies
tool-permission requests. Use a normal assigned run for interactive tool
approval. No existing unrelated CLI process is inspected or attached.

## Embed

A host can use `Open`, `Store.Register` and `Store.Start` to run the same client.
The registration callback supplies the code only for fresh enrollment. The
host supplies the local consent decision. For an embedded driver supply
`Registration.Manifest` with an application-controlled `Runtime.Executor`.
Use `NewLink` for the Kao file, steering and live-session extensions. The
native CLI will not execute arbitrary manifest names.

To expose an existing application session, pass an authenticated `NewLink`,
a fresh grant, the application session and a separate filtered event stream
to `remote.ShareSession` from the parent GoAgent module. Specify `LinkID` to
select a project grant explicitly. An ambiguous grant is refused. The host
keeps sole ownership of the original Events channel, credential and shutdown.

## Recovery and tests

Use `connect status` with the same server, account and data directory. Restart
`connect start` after an outage to drain original event batches. If the previous
process might have started, it will not be automatically restarted. Inspect
the original device and its children. Only after verifying that all have stopped,
use `connect reconcile --run RUN_ID --confirm-stopped` with the same profile.
The original terminal result is kept if present. Otherwise the uncertain run
is recorded as failed. No success is inferred from loss of the connection.

```sh
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
```

The parent module and this module have separate test suites. The connector
tests use disposable credentials and protocol peers. See NOTICE for provenance.

### CodeBuddy protocol selection

`--agents codebuddy` starts the locally installed CodeBuddy CLI with `--acp`. Ensure the device process PATH resolves a supported Node.js version (CodeBuddy 2.191.3 requires at least 18.20.8). Use `--agents codebuddy-native` only for the explicit vendor SDK backend, with its own grant and session identity. A failed ACP initialization or session continuation will not switch to native. A previously enrolled `codebuddy` session using the vendor SDK can continue through ACP using its existing locally bound ID. Only a matching account, agent, workspace and logical conversation can resume it; no replacement conversation is created if continuation fails.

On Windows, install the CLI for the current user, then run the same register and start commands from PowerShell with `goagent.exe`. The connector creates a private Windows ACL for each new credential profile, uses Job Objects to stop all owned subprocesses, and accepts native executables or safe local batch launchers. No administrator privileges are required. Use Windows 10/11 or Windows Server with nested Job Objects. A shared or reparse-point profile is rejected.
