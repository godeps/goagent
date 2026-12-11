package qoder

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	core "github.com/godeps/goagent/driver/interactive/support"
)

// qoderSession manages a multi-turn Qoder conversation.
// Each Send() spawns `qodercli -p --output-format stream-json --input-format stream-json`
// and writes the prompt to stdin as a single stream-json user frame.
// Subsequent turns use `-r <sessionID>` to resume the conversation.
type qoderSession struct {
	cmd            string
	extraArgs      []string // extra args from cmd, prepended before qoder args
	workDir        string
	model          string
	mode           string
	extraEnv       []string
	events         chan core.Event
	sessionID      atomic.Value // stores string
	ctx            context.Context
	cancel         context.CancelFunc
	wg             sync.WaitGroup
	lifecycleMu    sync.Mutex
	busy           bool
	closeOnce      sync.Once
	closeErr       error
	alive          atomic.Bool
	startupWarning string

	textMu             sync.Mutex
	assistantTextByID  map[string]string
	assistantTextOrder []string
}

const maxAssistantTextCacheEntries = 1024

// StartupWarning implements core.StartupWarner. Returns a non-empty string
// when the session was started under degraded conditions (e.g. yolo mode
// silently skipped under root).
func (qs *qoderSession) StartupWarning() string { return qs.startupWarning }

func newQoderSession(ctx context.Context, cmd string, extraArgs []string, workDir, model, mode, resumeID string, extraEnv []string) (*qoderSession, error) {
	sessionCtx, cancel := context.WithCancel(ctx)

	qs := &qoderSession{
		cmd:       cmd,
		extraArgs: extraArgs,
		workDir:   workDir,
		model:     model,
		mode:      mode,
		extraEnv:  extraEnv,
		events:    make(chan core.Event, 64),
		ctx:       sessionCtx,
		cancel:    cancel,

		assistantTextByID: make(map[string]string),
	}
	qs.alive.Store(true)

	// Detect root-induced yolo downgrade and surface it to the IM user via StartupWarning.
	// The actual flag skip happens inside Send() when building the CLI args.
	if mode == "yolo" && os.Geteuid() == 0 {
		qs.startupWarning = "⚠️ Running as root: --dangerously-skip-permissions (yolo mode) is not supported and has been skipped. The agent may pause on high-risk operations."
	}

	if resumeID != "" && resumeID != core.ContinueSession {
		qs.sessionID.Store(resumeID)
	}

	return qs, nil
}

func (qs *qoderSession) Send(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	qs.lifecycleMu.Lock()
	if !qs.alive.Load() {
		qs.lifecycleMu.Unlock()
		return errors.New("session is closed")
	}
	if qs.busy {
		qs.lifecycleMu.Unlock()
		return core.ErrAgentTurnBusy
	}
	qs.busy = true
	qs.wg.Add(1)
	qs.lifecycleMu.Unlock()
	handedOff := false
	defer func() {
		if !handedOff {
			qs.releaseTurn()
			qs.wg.Done()
		}
	}()

	if len(images) > 0 {
		return errors.New("qoder: image attachments unsupported")
	}
	if len(files) > 0 {
		filePaths := core.SaveFilesToDisk(qs.workDir, messageID, files)
		prompt = core.AppendFileRefs(prompt, filePaths)
	}
	if !qs.alive.Load() {
		return fmt.Errorf("session is closed")
	}

	// The prompt is delivered via stdin (stream-json input) rather than as a
	// positional argument. qodercli's CLI parser treats a positional query
	// starting with "-" as an unknown option, and cc-connect prepends
	// "--- Reply chain ..." when a message is a reply, which previously broke
	// parsing with `error: unknown option '--'`.
	args := append(append([]string{}, qs.extraArgs...), "-p", "--output-format", "stream-json", "--input-format", "stream-json", "-w", qs.workDir)

	sid := qs.CurrentSessionID()
	if sid != "" {
		args = append(args, "-r", sid)
	}

	if qs.mode == "yolo" {
		if os.Geteuid() == 0 {
			slog.Warn("qoderSession: --dangerously-skip-permissions not allowed under root, skipping flag")
		} else {
			args = append(args, "--dangerously-skip-permissions")
		}
	}

	if qs.model != "" {
		args = append(args, "--model", qs.model)
	}

	slog.Debug("qoderSession: launching", "resume", sid != "", "args_len", len(args))

	cmd := exec.CommandContext(qs.ctx, qs.cmd, args...)
	cmd.Dir = qs.workDir
	if len(qs.extraEnv) > 0 {
		cmd.Env = core.MergeEnv(os.Environ(), qs.extraEnv)
	}
	prepareCmdForKill(cmd)
	cmd.Cancel = func() error { return forceKillCmd(cmd) }
	cmd.WaitDelay = 2 * time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("qoderSession: stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("qoderSession: stdout pipe: %w", err)
	}

	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return fmt.Errorf("qoderSession: start: %w", err)
	}

	// From this point the readLoop goroutine is the sole owner of cmd.Wait().
	// On any stdin error we kill the process (process-group) and let readLoop
	// drain stdout and reap the zombie — Send() never calls Wait() itself.

	// Deliver the prompt as a single stream-json user frame, then close stdin
	// (EOF) so qodercli processes this turn and exits.
	frame, err := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": prompt},
	})
	if err != nil {
		_ = stdin.Close()
		_ = forceKillCmd(cmd)
		handedOff = true
		go qs.readLoop(cmd, stdout)
		return fmt.Errorf("qoderSession: marshal prompt: %w", err)
	}
	if _, err := stdin.Write(append(frame, '\n')); err != nil {
		_ = stdin.Close()
		_ = forceKillCmd(cmd)
		handedOff = true
		go qs.readLoop(cmd, stdout)
		return fmt.Errorf("qoderSession: write stdin: %w", err)
	}
	if err := stdin.Close(); err != nil {
		_ = forceKillCmd(cmd)
		handedOff = true
		go qs.readLoop(cmd, stdout)
		return fmt.Errorf("qoderSession: close stdin: %w", err)
	}

	handedOff = true
	go qs.readLoop(cmd, stdout)

	return nil
}

// releaseTurn is called only by the owner of the current turn.
func (qs *qoderSession) releaseTurn() {
	qs.lifecycleMu.Lock()
	qs.busy = false
	qs.lifecycleMu.Unlock()
}

func (qs *qoderSession) readLoop(cmd *exec.Cmd, stdout io.ReadCloser) {
	defer qs.wg.Done()
	var terminal *streamEvent
	var protocolErr error
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		if scanner.Text() == "" {
			continue
		}
		var raw streamEvent
		if err := json.Unmarshal(scanner.Bytes(), &raw); err != nil {
			// Native diagnostics may be non-JSON; never treat those lines as an answer.
			continue
		}
		if raw.SessionID != "" {
			if sid := qs.CurrentSessionID(); sid != "" && sid != raw.SessionID {
				protocolErr = errors.New("qoder native session identity changed")
				_ = forceKillCmd(cmd)
				break
			}
			qs.sessionID.Store(raw.SessionID)
		}
		if raw.Type == "result" {
			if terminal != nil {
				protocolErr = errors.New("qoder emitted multiple terminal results")
				_ = forceKillCmd(cmd)
				break
			}
			terminal = &raw
			continue
		}
		if terminal == nil {
			qs.handleEvent(&raw)
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil {
		_ = forceKillCmd(cmd)
	}
	exitErr := cmd.Wait()
	// Mark the turn settled before delivering terminal events so a caller
	// observing the result can immediately send the next turn.
	// Serialize the release and terminal enqueue: a concurrent Send must
	// not overtake the previous terminal.
	qs.lifecycleMu.Lock()
	defer qs.lifecycleMu.Unlock()
	qs.busy = false
	if qs.ctx.Err() != nil {
		return
	}
	err := protocolErr
	if err == nil && scanErr != nil {
		err = fmt.Errorf("qoder stream: %w", scanErr)
	}
	if err == nil && exitErr != nil {
		err = fmt.Errorf("qoder process: %w", exitErr)
	}
	if err == nil && terminal == nil {
		err = errors.New("qoder exited without an explicit result")
	}
	if err != nil {
		select {
		case qs.events <- core.Event{Type: core.EventError, Error: err, Done: true, SessionID: qs.CurrentSessionID()}:
		case <-qs.ctx.Done():
		}
		return
	}
	qs.handleResult(terminal)
}

// ── stream-json event structures ─────────────────────────────

type streamEvent struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Done      bool   `json:"done"`
	IsError   bool   `json:"is_error"`
	Usage     struct {
		Input      int `json:"input_tokens"`
		Output     int `json:"output_tokens"`
		CacheRead  int `json:"cache_read_input_tokens"`
		CacheWrite int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	Message *streamMessage `json:"message"`
	Result  string         `json:"result"` // qodercli 0.2.x: final text in top-level result field
}

type streamMessage struct {
	ID         string          `json:"id"`
	Role       string          `json:"role"`
	Status     string          `json:"status"`
	StopReason string          `json:"stop_reason"`
	Content    json.RawMessage `json:"content"`
}

type contentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Name     string `json:"name"`
	Input    string `json:"input"`
	Reason   string `json:"reason"`
	Content  string `json:"content"`
	Finished bool   `json:"finished"`
}

// ── event handling ───────────────────────────────────────────

func (qs *qoderSession) handleEvent(ev *streamEvent) {
	if ev.SessionID != "" {
		qs.sessionID.Store(ev.SessionID)
	}

	switch ev.Type {
	case "system":
		slog.Debug("qoderSession: init", "session_id", ev.SessionID)

	case "assistant":
		qs.handleAssistant(ev)

	case "result":
		qs.handleResult(ev)
	}
}

func (qs *qoderSession) handleAssistant(ev *streamEvent) {
	if ev.Message == nil {
		return
	}

	var items []contentItem
	if err := json.Unmarshal(ev.Message.Content, &items); err != nil {
		return
	}

	// qodercli <0.2 uses Status="finished" for final messages.
	// Newer stream-json output can reuse the same message id for thinking,
	// redacted thinking, partial text, and final text frames.
	isFinished := ev.Message.Status == "finished" ||
		ev.Message.StopReason == "end_turn" ||
		ev.Message.StopReason == "tool_use"

	for _, item := range items {
		switch item.Type {
		case "text":
			if !qs.emitAssistantText(ev.Message.ID, item.Text) {
				return
			}

		case "function":
			if !isFinished {
				continue
			}
			inputPreview := extractToolPreview(item.Input)
			evt := core.Event{Type: core.EventToolUse, ToolName: item.Name, ToolInput: inputPreview}
			select {
			case qs.events <- evt:
			case <-qs.ctx.Done():
				return
			}
		}
	}
}

func (qs *qoderSession) emitAssistantText(messageID, text string) bool {
	if text == "" {
		return true
	}

	chunk := text
	if messageID != "" {
		qs.textMu.Lock()
		if qs.assistantTextByID == nil {
			qs.assistantTextByID = make(map[string]string)
		}
		prev := qs.assistantTextByID[messageID]
		switch {
		case text == prev:
			qs.textMu.Unlock()
			return true
		case prev != "" && strings.HasPrefix(text, prev):
			chunk = strings.TrimPrefix(text, prev)
			qs.setAssistantTextLocked(messageID, text)
		case prev != "":
			// qoder occasionally sends a standalone fragment after cumulative
			// frames; emit only the new fragment and remember the joined text.
			qs.setAssistantTextLocked(messageID, prev+text)
		default:
			qs.setAssistantTextLocked(messageID, text)
		}
		qs.textMu.Unlock()
	}

	if chunk == "" {
		return true
	}
	evt := core.Event{Type: core.EventText, Content: chunk}
	select {
	case qs.events <- evt:
		return true
	case <-qs.ctx.Done():
		return false
	}
}

func (qs *qoderSession) setAssistantTextLocked(messageID, text string) {
	if _, ok := qs.assistantTextByID[messageID]; !ok {
		qs.assistantTextOrder = append(qs.assistantTextOrder, messageID)
		if len(qs.assistantTextOrder) > maxAssistantTextCacheEntries {
			evictID := qs.assistantTextOrder[0]
			copy(qs.assistantTextOrder, qs.assistantTextOrder[1:])
			qs.assistantTextOrder = qs.assistantTextOrder[:len(qs.assistantTextOrder)-1]
			delete(qs.assistantTextByID, evictID)
		}
	}
	qs.assistantTextByID[messageID] = text
}

func (qs *qoderSession) handleResult(ev *streamEvent) {
	if ev.IsError || (ev.Subtype != "" && ev.Subtype != "success") {
		select {
		case qs.events <- core.Event{Type: core.EventError, Error: errors.New("qoder reported unsuccessful result"), Done: true, SessionID: qs.CurrentSessionID()}:
		case <-qs.ctx.Done():
		}
		return
	}
	var finalText string

	// qodercli <0.2: result text is in message.content[].text
	if ev.Message != nil {
		var items []contentItem
		if err := json.Unmarshal(ev.Message.Content, &items); err == nil {
			for _, item := range items {
				if item.Type == "text" && item.Text != "" {
					finalText = item.Text
				}
			}
		}
	}

	// qodercli 0.2.x: result text is in top-level "result" field
	if finalText == "" && ev.Result != "" {
		finalText = ev.Result
	}

	evt := core.Event{Type: core.EventResult, Content: finalText, SessionID: qs.CurrentSessionID(), Done: true, InputTokens: ev.Usage.Input, OutputTokens: ev.Usage.Output, CacheReadInputTokens: ev.Usage.CacheRead, CacheCreationInputTokens: ev.Usage.CacheWrite}
	select {
	case qs.events <- evt:
	case <-qs.ctx.Done():
		return
	}
}

func (qs *qoderSession) RespondPermission(_ string, _ core.PermissionResult) error {
	return errors.New("qoder interactive approval unsupported")
}

func (qs *qoderSession) Events() <-chan core.Event {
	return qs.events
}

func (qs *qoderSession) CurrentSessionID() string {
	v, _ := qs.sessionID.Load().(string)
	return v
}

func (qs *qoderSession) Alive() bool {
	return qs.alive.Load()
}

func (qs *qoderSession) Close() error {
	qs.closeOnce.Do(func() {
		qs.cancel()
		qs.lifecycleMu.Lock()
		qs.alive.Store(false)
		qs.lifecycleMu.Unlock()
		done := make(chan struct{})
		go func() { qs.wg.Wait(); close(done) }()
		select {
		case <-done:
			close(qs.events)
		case <-time.After(8 * time.Second):
			qs.closeErr = errors.New("qoder shutdown did not confirm process cleanup")
		}
	})
	return qs.closeErr
}

// ── helpers ──────────────────────────────────────────────────

// extractToolPreview parses the JSON input of a tool call and returns a short preview string.
func extractToolPreview(inputJSON string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(inputJSON), &m); err != nil {
		return inputJSON
	}
	if cmd, ok := m["command"].(string); ok {
		return cmd
	}
	if file, ok := m["file_path"].(string); ok {
		return file
	}
	if pattern, ok := m["pattern"].(string); ok {
		return pattern
	}
	if query, ok := m["query"].(string); ok {
		return query
	}
	return inputJSON
}

func truncStr(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "..."
}
