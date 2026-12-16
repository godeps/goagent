// Package stdio manages one explicitly configured subprocess. It does not
// authorize commands, create sandboxes or supervise descendant process trees.
package stdio

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type Options struct {
	Command    string
	Args       []string
	Dir        string
	Env        []string
	InheritEnv bool
	Stderr     io.Writer
	// TransformEnv permits the host to add trace propagation and enforce policy.
	TransformEnv func([]string) []string
	Grace        time.Duration
	// CommandHook allows the host to install process-tree cancellation before Start.
	CommandHook func(*exec.Cmd) error
}

type Process struct {
	Input     io.WriteCloser
	Output    io.ReadCloser
	done      chan struct{}
	cancel    context.CancelFunc
	closeOnce sync.Once
	grace     time.Duration
	err       error // immutable after done closes
}

func Start(ctx context.Context, opts Options) (*Process, error) {
	if opts.Command == "" {
		return nil, errors.New("missing subprocess command")
	}
	life, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(life, opts.Command, opts.Args...)
	cmd.Dir, cmd.Stderr = opts.Dir, opts.Stderr
	cmd.WaitDelay = 2 * time.Second
	env := append([]string{}, opts.Env...)
	if opts.InheritEnv {
		env = append(cmd.Environ(), env...)
	}
	if opts.TransformEnv != nil {
		env = opts.TransformEnv(env)
	}
	// Non-nil even after a transform: empty means no inheritance.
	cmd.Env = append([]string{}, env...)
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	// Own the pipe rather than use StdoutPipe: Wait must not discard unread
	// protocol records when the agent exits before the caller consumes them.
	output, writer, err := os.Pipe()
	if err != nil {
		cancel()
		input.Close()
		return nil, err
	}
	cmd.Stdout = writer
	if opts.CommandHook != nil {
		if err := opts.CommandHook(cmd); err != nil {
			cancel()
			input.Close()
			output.Close()
			writer.Close()
			return nil, err
		}
	}
	if err := cmd.Start(); err != nil {
		cancel()
		input.Close()
		output.Close()
		writer.Close()
		return nil, err
	}
	writer.Close()
	grace := opts.Grace
	if grace <= 0 {
		grace = 2 * time.Second
	}
	p := &Process{Input: input, Output: output, done: make(chan struct{}), cancel: cancel, grace: grace}
	context.AfterFunc(life, func() { input.Close(); output.Close() })
	go func() { p.err = cmd.Wait(); close(p.done) }()
	return p, nil
}

func (p *Process) Done() <-chan struct{} { return p.done }
func (p *Process) Wait() error           { <-p.done; return p.err }

func (p *Process) Close() error {
	p.closeOnce.Do(func() {
		p.Input.Close()
		timer := time.NewTimer(p.grace)
		defer timer.Stop()
		select {
		case <-p.done:
		case <-timer.C:
			p.cancel()
			<-p.done
		}
		p.cancel()
		p.Output.Close()
	})
	return nil
}
