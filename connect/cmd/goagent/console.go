package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/godeps/goagent/connect"
	"github.com/godeps/goagent/driver/interactive/codex"
	"github.com/godeps/goagent/interactive"
	"github.com/godeps/goagent/remote"
	"os"
	"os/exec"
	"time"
)

// The console owns the native session. An observer never drains its event
// channel and stopping a share does not close the native thread.
func console(ctx context.Context, store *connect.Store, alias, logical, linkID string, control, httpLocal bool, duration time.Duration) error {
	if duration <= 0 || duration > 24*time.Hour {
		return errors.New("duration must be positive and at most 24h")
	}
	if e := connect.CheckPlatform(); e != nil {
		return e
	}
	lock, e := store.Lock()
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = store.Reload(); e != nil {
		return e
	}
	snap := store.Snapshot()
	if !snap.Profile.Paired || snap.Active != nil {
		return errors.New("paired device with no unresolved execution required")
	}
	cwd, native, e := store.LocalSession("codex", alias, logical)
	if e != nil {
		return e
	}
	cmd, e := exec.LookPath("codex")
	if e != nil {
		return e
	}
	a, e := codex.New(map[string]any{"cmd": cmd, "work_dir": cwd, "backend": "app_server", "mode": "suggest"})
	if e != nil {
		return e
	}
	defer a.Stop()
	session, e := a.StartSession(ctx, native)
	if e != nil {
		return e
	}
	defer session.Close()
	if native != "" && session.CurrentSessionID() != native {
		return errors.New("native session mismatch")
	}
	var stream chan interactive.Event
	var stop context.CancelFunc
	var end chan error
	detach := func() {
		if stop != nil {
			stop()
			<-end
			stop = nil
			stream = nil
			end = nil
		}
	}
	defer detach()
	share := func() {
		if stop != nil {
			return
		}
		var sc context.Context
		sc, stop = context.WithCancel(ctx)
		stream = make(chan interactive.Event, 128)
		end = make(chan error, 1)
		g := remote.Grant{ID: rand.Text(), Agent: "codex", Workspace: alias, Until: time.Now().UTC().Add(duration), Write: control, Steer: control, Cancel: control}
		go func(events <-chan interactive.Event, done chan error) {
			link := connect.NewLink(store, httpLocal)
			link.LinkID = linkID
			done <- remote.ShareSession(sc, link, g, session, events)
		}(stream, end)
		fmt.Fprintln(os.Stderr, "Sharing for", duration, ". /unshare disconnects remote control. /quit exits. Write access:", control)
	}
	share()
	lines := make(chan string)
	go func() {
		defer close(lines)
		s := bufio.NewScanner(os.Stdin)
		for s.Scan() {
			select {
			case <-ctx.Done():
				return
			case lines <- s.Text():
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-end:
			stop()
			stream = nil
			end = nil
			stop = nil
			if ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "Sharing ended. Local session retained.")
			}
		case line, ok := <-lines:
			if !ok || line == "/quit" {
				return nil
			}
			switch line {
			case "/unshare":
				detach()
			case "/share":
				share()
			case "":
			default:
				if e := session.Send(line, rand.Text(), nil, nil); e != nil {
					fmt.Fprintln(os.Stderr, "send failed")
				}
			}
		case ev, ok := <-session.Events():
			if !ok {
				return nil
			}
			switch ev.Type {
			case interactive.EventPermissionRequest:
				_ = session.RespondPermission(ev.RequestID, interactive.PermissionResult{Behavior: "deny", Message: "shared console does not grant tools"})
			case interactive.EventText, interactive.EventResult:
				fmt.Print(ev.Content)
			}
			if stream != nil {
				select {
				case stream <- ev:
				default:
					detach()
					fmt.Fprintln(os.Stderr, "Viewer is too slow. Sharing stopped.")
				}
			}
		}
	}
}
