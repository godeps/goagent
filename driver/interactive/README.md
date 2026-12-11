# Interactive native agent drivers

Source: GoIM bridge/agent at c1f84ea1 and the compatible GoAgent contract migration
at 7054be3. Derived from CC-Connect (MIT); see LICENSE. The original GoIM bridge
snapshot combined CC-Connect upstream 52ebf906 and GoDeps fork 9f224cc7.

Import a provider package and call its New(opts), or use all.NewRegistry().
These are long-lived native/CLI sessions, not the supervised per-turn runner.
The embedding host must authorize workspaces, process environment and tools,
route approvals and validate native session ownership. Do not accept arbitrary
untrusted driver options or apply these legacy CLI adapters as sandbox guarantees.

Migrated drivers: ACP, Copilot, Cursor, Devin, iFlow, Kimi, OpenCode, Qoder,
Reasonix, tmux. The provider-specific tests are transferred with the code.
Codex, Claude Code, Antigravity, Gemini and Pi interactive adapters retain
host-specific behavior in GoIM pending subsequent extraction and host integration
regressions; Codex and Claude per-turn native drivers are already in runner.
