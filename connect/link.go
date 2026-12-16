package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/godeps/goagent/remote"
	wire "github.com/godeps/goim/remote"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// Link extends the standard GoIM device protocol. Only the original pinned
// enrollment URL is allowed. Never follow redirects with a device token.
type Link struct {
	profile  Profile
	insecure bool
	Client   *http.Client
	LinkID   string
}

func NewLink(s *Store, allowLoopback bool) *Link {
	return &Link{profile: s.Snapshot().Profile, insecure: allowLoopback}
}
func (l *Link) call(ctx context.Context, path string, input, out any) error {
	p := l.profile
	if !p.Paired {
		return errors.New("not paired")
	}
	if _, e := wire.NewClient(p.BaseURL, p.Credentials, wire.ClientOptions{AllowHTTP: l.insecure}); e != nil {
		return e
	}
	raw, e := json.Marshal(input)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, e := http.NewRequestWithContext(ctx, "POST", p.BaseURL+"/device/"+path, bytes.NewReader(raw))
	if e != nil {
		return e
	}
	r.Header.Set("Authorization", "Bearer "+p.Credentials.Token)
	r.Header.Set("Content-Type", "application/json")
	var hc http.Client
	if l.Client != nil {
		hc = *l.Client
	}
	hc.Jar = nil
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, e := hc.Do(r)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return &wire.Error{Code: "device_request_rejected", Status: res.StatusCode}
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if e != nil {
		return e
	}
	return json.Unmarshal(body, out)
}
func (l *Link) Exchange(ctx context.Context, x remote.Exchange) (remote.Reply, error) {
	var out remote.Reply
	_, _, e := l.local(x.Grant.Agent, x.Grant.Workspace, "")
	if e != nil {
		return out, e
	}
	e = l.call(ctx, "live", struct {
		remote.Exchange
		LinkID string
	}{x, l.LinkID}, &out)
	if wire.ErrorStatus(e) == 403 || wire.ErrorStatus(e) == 401 || wire.ErrorStatus(e) == 410 {
		return remote.Reply{Detached: true}, nil
	}
	return out, e
}
func (l *Link) local(agent, alias, session string) (string, string, error) {
	s := &Store{state: State{Profile: l.profile}}
	return s.authorize(wire.Run{Agent: agent, Workspace: alias, SessionID: session})
}

// LocalSession resolves an explicit logical session through the private local
// journal. Native IDs from the browser are never passed to a driver.
func (s *Store) LocalSession(agent, alias, session string) (string, string, error) {
	cwd, native, e := s.authorize(wire.Run{Agent: agent, Workspace: alias, SessionID: session})
	if e == nil && session != "" && native == "" {
		e = errors.New("unknown local session")
	}
	return cwd, native, e
}

type controls struct {
	link *Link
	run  wire.Run
}
type steerRequest struct {
	RunID, AttemptID, TurnID, ID, State string
	Fence                               uint64
}

func (c *controls) request(turn string) steerRequest {
	return steerRequest{RunID: c.run.ID, AttemptID: c.run.AttemptID, TurnID: turn, Fence: c.run.Fence}
}
func (c *controls) Next(ctx context.Context, turn string) (string, string, error) {
	var out remote.Command
	e := c.link.call(ctx, "steer", c.request(turn), &out)
	if e != nil {
		return "", "", e
	}
	if out.ID != "" && (out.Kind != "steer" || out.Share != c.run.ID) {
		return "", "", remote.ErrDenied
	}
	return out.ID, out.Text, nil
}
func (c *controls) Report(ctx context.Context, turn, id string, err error) {
	q := c.request(turn)
	q.ID = id
	q.State = "sent"
	if err != nil {
		q.State = "unknown"
	}
	var out remote.Command
	_ = c.link.call(ctx, "steer", q, &out)
}

func CheckPlatform() error {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return errors.New("native process tree supervision requires Linux, macOS or Windows")
	}
	return nil
}
func PrepareRemoteCommand(cmd *exec.Cmd) error {
	if e := CheckPlatform(); e != nil {
		return e
	}
	return prepareCommand(cmd)
}
func RemoteEnvironment() map[string]string {
	out := map[string]string{}
	for _, k := range []string{"HOME", "USER", "PATH", "SHELL", "LANG", "LC_ALL", "TMPDIR", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "SSL_CERT_FILE", "SSL_CERT_DIR", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "SystemRoot", "WINDIR", "ComSpec", "TEMP", "TMP", "PATHEXT", "HOMEDRIVE", "HOMEPATH"} {
		if v, ok := os.LookupEnv(k); ok {
			out[k] = v
		}
	}
	return out
}
