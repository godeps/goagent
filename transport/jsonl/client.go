// Package jsonl supplies a bounded, object-only, newline-framed transport
// for native agent protocols. Protocol meaning remains with the caller.
package jsonl

import (
	"bufio"
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/godeps/goagent/transport/stdio"
)

const MaxRecordSize = 16 << 20

type Record map[string]any

type Client struct {
	process   *stdio.Process
	events    chan Record
	finished  chan struct{}
	stop      context.CancelFunc
	writeMu   sync.Mutex
	closeOnce sync.Once
	readErr   error // published by closing events
}

func Start(ctx context.Context, command string, args []string, cwd string, env []string, stderr io.Writer) (*Client, error) {
	readCtx, stop := context.WithCancel(ctx)
	p, err := stdio.Start(readCtx, stdio.Options{Command: command, Args: args, Dir: cwd, Env: env, Stderr: stderr})
	if err != nil {
		stop()
		return nil, err
	}
	c := &Client{process: p, events: make(chan Record), finished: make(chan struct{}), stop: stop}
	go c.read(readCtx)
	return c, nil
}

func (c *Client) read(ctx context.Context) {
	defer close(c.finished)
	defer close(c.events)
	scan := bufio.NewScanner(c.process.Output)
	scan.Buffer(make([]byte, 64<<10), MaxRecordSize)
	scan.Split(func(data []byte, eof bool) (int, []byte, error) {
		if n := bytes.IndexByte(data, '\n'); n >= 0 {
			return n + 1, bytes.TrimSuffix(data[:n], []byte{'\r'}), nil
		}
		if eof && len(data) > 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		return 0, nil, nil
	})
	for scan.Scan() {
		var item Record
		if err := json.Unmarshal(scan.Bytes(), &item); err != nil || item == nil {
			if err == nil {
				err = errors.New("expected JSON object")
			}
			c.readErr = fmt.Errorf("invalid JSONL record: %w", err)
			c.stop()
			return
		}
		select {
		case c.events <- item:
		case <-ctx.Done():
			return
		}
	}
	c.readErr = scan.Err()
	if c.readErr != nil {
		c.stop()
	}
}

func (c *Client) Send(item Record) error {
	if item == nil {
		return errors.New("nil JSONL record")
	}
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	if len(data) >= MaxRecordSize {
		return errors.New("JSONL record too large")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.process.Input.Write(append(data, '\n'))
	return err
}
func (c *Client) Next(ctx context.Context) (Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case item, ok := <-c.events:
		if ok {
			return item, nil
		}
		if c.readErr != nil {
			return nil, c.readErr
		}
		select {
		case <-c.process.Done():
			if err := c.process.Wait(); err != nil {
				return nil, err
			}
		default:
		}
		return nil, io.ErrUnexpectedEOF
	}
}
func (c *Client) Done() <-chan struct{} { return c.process.Done() }
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		// Cancel blocked record delivery as well as the subprocess on closure.
		_ = c.process.Close()
		c.stop()
		<-c.finished
	})
	return nil
}
