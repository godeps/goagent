package connect

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/godeps/goagent/runner"
	wire "github.com/godeps/goim/remote"
)

type transfer struct {
	RunID, AttemptID   string
	Fence              uint64
	Kind, Name, Digest string
	Data               []byte
}
type fileSpec struct{ Name, Digest string }
type plan struct {
	Isolated bool
	Inputs   []fileSpec
	Outputs  []string
}

const maxFile = 1 << 20
const maxTotal = 8 << 20

var errManifest = errors.New("invalid remote file manifest or content")

func fileName(s string) bool {
	if !filepath.IsLocal(s) || filepath.ToSlash(filepath.Clean(s)) != s || strings.ContainsAny(s, "\\:\x00") || len(s) > 512 {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}
func digestFile(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (l *Link) transfer(ctx context.Context, x transfer, out any) error {
	var err error
	for n := 0; n < 3; n++ {
		if n > 0 {
			if e := wait(ctx, time.Duration(n)*250*time.Millisecond); e != nil {
				return e
			}
		}
		err = l.call(ctx, "files", x, out)
		if err == nil || permanent(err) {
			break
		}
	}
	return err
}
func (l *Link) prepare(ctx context.Context, base string, x transfer) (string, []string, error) {
	var p plan
	x.Kind = "plan"
	if e := l.transfer(ctx, x, &p); e != nil {
		return "", nil, e
	}
	if !p.Isolated {
		if len(p.Inputs)+len(p.Outputs) > 0 {
			return "", nil, errManifest
		}
		return base, nil, nil
	}
	name := "kao-" + x.RunID
	if x.RunID == "" || !fileName(name) || strings.Contains(name, "/") || len(p.Inputs)+len(p.Outputs) > 256 {
		return "", nil, errManifest
	}
	for _, f := range p.Outputs {
		if !fileName(f) {
			return "", nil, errManifest
		}
	}
	root, e := os.OpenRoot(base)
	if e != nil {
		return "", nil, e
	}
	defer root.Close()
	if e = root.Mkdir(name, 0700); e != nil {
		return "", nil, e
	}
	dir, e := root.OpenRoot(name)
	if e != nil {
		return "", nil, e
	}
	defer dir.Close()
	total := 0
	for _, f := range p.Inputs {
		if !fileName(f.Name) {
			return "", nil, errManifest
		}
		x.Kind = "get"
		x.Name = f.Name
		var b struct {
			Name, Digest string
			Data         []byte
		}
		if e = l.transfer(ctx, x, &b); e != nil {
			return "", nil, e
		}
		total += len(b.Data)
		if b.Name != f.Name || b.Digest != f.Digest || len(b.Data) > maxFile || total > maxTotal || digestFile(b.Data) != f.Digest {
			return "", nil, errManifest
		}
		if e = dir.MkdirAll(filepath.Dir(f.Name), 0700); e != nil {
			return "", nil, e
		}
		out, e := dir.OpenFile(f.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return "", nil, e
		}
		_, e = out.Write(b.Data)
		ce := out.Close()
		if e != nil {
			return "", nil, e
		}
		if ce != nil {
			return "", nil, ce
		}
	}
	return filepath.Join(base, name), p.Outputs, nil
}
func (l *Link) upload(ctx context.Context, cwd string, x transfer, outputs []string) error {
	if len(outputs) == 0 {
		return nil
	}
	root, e := os.OpenRoot(cwd)
	if e != nil {
		return e
	}
	defer root.Close()
	total := 0
	for _, name := range outputs {
		if !fileName(name) {
			return errManifest
		}
		path := ""
		for _, part := range strings.Split(name, "/") {
			path = filepath.Join(path, part)
			st, e := root.Lstat(path)
			if e != nil || st.Mode()&os.ModeSymlink != 0 || filepath.ToSlash(path) == name && (!st.Mode().IsRegular() || st.Size() > maxFile) {
				return errManifest
			}
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || !singleLink(f, info) {
			f.Close()
			return errManifest
		}
		b, e := io.ReadAll(io.LimitReader(f, maxFile+1))
		f.Close()
		total += len(b)
		if e != nil || len(b) > maxFile || total > maxTotal {
			return errManifest
		}
		x.Kind = "put"
		x.Name = name
		x.Data = b
		x.Digest = digestFile(b)
		var ack bool
		if e = l.transfer(ctx, x, &ack); e != nil {
			return e
		}
		if !ack {
			return errManifest
		}
	}
	return nil
}
func (r *Runtime) runWithFiles(ctx context.Context, run wire.Run, req runner.Request, emit runner.Emitter, approve runner.Approver) (runner.Result, error) {
	if r.Link == nil {
		return r.Executor.Run(ctx, req, emit, approve)
	}
	x := transfer{RunID: run.ID, AttemptID: run.AttemptID, Fence: run.Fence}
	dir, outputs, e := r.Link.prepare(ctx, req.CWD, x)
	if e != nil || ctx.Err() != nil {
		if ctx.Err() != nil {
			return runner.Result{Stopped: true, State: wire.EventCancelled}, ctx.Err()
		}
		return runner.Result{Stopped: true, State: wire.EventFailed}, e
	}
	req.CWD = dir
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() {
		return runner.Result{Stopped: true, State: wire.EventFailed}, errManifest
	}
	result, e := r.Executor.Run(ctx, req, emit, approve)
	if e == nil && result.Stopped && result.State == wire.EventCompleted {
		after, err := os.Lstat(dir)
		if err != nil || !after.IsDir() || !os.SameFile(before, after) {
			result.State = wire.EventFailed
			return result, errManifest
		}
		if e = r.Link.upload(ctx, dir, x, outputs); e != nil {
			result.State = wire.EventFailed
		}
	}
	return result, e
}
