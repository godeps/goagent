# ACP execution in GoAgent

CodeBuddy defaults to ACP for supervised finite tasks and interactive sessions.
The CLI must already be installed and authenticated in the local user's
environment. GoAgent never installs a CLI or switches models or backends when
a request fails.

## Host integration

The finite runner accepts CodeBuddy through Executor.CodeBuddyPath, or any
additional explicitly authorized program via Executor.ACP (name to ACPConfig).
Use a controlled environment, approved working directory, command hook and
verified process-tree stopper on every call. ACP initializes over stdio using
the existing typed ACP SDK. Only end_turn is a successful result; refusal,
limits, cancellation and missing terminal replies remain distinct outcomes.
Unknown outcome is never automatically retried.

Session IDs returned by the finite ACP runner are prefixed acp: and must be
stored by the host with the exact agent/backend/account/workspace. A prior vendor-native CodeBuddy ID may resume through ACP only when the host
sets AllowLegacyCodeBuddySession for an exact previously stored local binding.
Connect enables this for its authorized `codebuddy` conversation; the original
opaque ID stays unchanged. Other agent IDs and untrusted raw IDs are rejected. Session continuation must
be advertised and successful; replayed history is not emitted as new output.
The remote client permits only locally configured executable and arguments.

The host advertises no ACP filesystem or terminal RPC support. Agents may use
their own local tools under their own permission and host isolation policy.
Only allow_once or reject_once choices can be selected for a recorded request.
The complete original tool input and fresh approval ID reach the host; no
persistent choice, unhandled terminal callback, filesystem callback,
or elicitation is approved automatically. Process supervision is not an OS
sandbox; use the host's existing dedicated user/filesystem policy.

The native CodeBuddy SDK is still available explicitly: runner
CodeBuddyBackend="native" (or the distinct Connect agent codebuddy-native),
interactive backend="native". Do not auto-switch on failure.
Interactive defaults to the existing ACP session driver, retaining vendor
configuration, model and thought-level negotiation. For host-managed process
trees provide both command_hook and stop_process functions to the interactive
ACP factory. An explicitly supplied env is a full replacement for CodeBuddy.

## Verification

Tests cover ACP initialization, streaming, exact session continuation, replay
suppression, refusal, limits, unexpected EOF, wrong session, one-time
approval, repeated requests, denial, cancellation and unconfirmed process
shutdown. A real CodeBuddy 2.191.3 Linux amd64 device registered against Kao
v1.7.2; its scoped write was approved and the declared JSON artifact was
returned and independently verified by SHA-256 and decoded contents. Two
additional bounded text turns in independent local ACP processes confirmed
exact session continuity. A bounded vendor SDK turn followed by an independent
ACP process also reproduced the prior random verification word with the same
provider session ID. None of these tests grants general filesystem
access or asserts native macOS/Windows provider execution.

The Node.js version used by the remote process matters: CodeBuddy 2.191.3
requires at least 18.20.8. MyServer had an older system node in one executor's
PATH; selecting its already installed /usr/local/bin/node fixed the
initialization without changing system configuration.
