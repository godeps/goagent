# Interactive native agent drivers

Source: GoIM bridge/agent at c1f84ea1 and the compatible GoAgent contract migration
at 7054be3. Derived from CC-Connect (MIT); see LICENSE. The original GoIM bridge
snapshot combined CC-Connect upstream 52ebf906 and GoDeps fork 9f224cc7.

Import a provider package and call its New(opts), or use all.NewRegistry().
These are long-lived native/CLI sessions, not the supervised per-turn runner.
The embedding host must authorize workspaces, process environment and tools,
route approvals and validate native session ownership. Do not accept arbitrary
untrusted driver options or apply these legacy CLI adapters as sandbox guarantees.

Bundled drivers: ACP, Antigravity, Claude Code, CodeBuddy, Codex,
Copilot, Cursor, Devin, Gemini, GoPI, Kimi, OpenCode, Pi, Qoder, Reasonix, tmux.
All formerly duplicated GoIM interactive driver implementations are in
GoAgent. GoIM retains host-specific integration tests and policy. iFlow is
removed, not silently mapped to another driver. For release evidence use
all.Catalog and docs/release-readiness.md.

GoPI is a native in-process adapter, separate from external Pi RPC; see [native integration](../../docs/native-gopi.md).
