package acp

import (
	"bufio"
	"encoding/json"
	"fmt"
	native "github.com/coder/acp-go-sdk"
	"github.com/godeps/goagent/transport/stdio"
	"io"
	"os"
	"testing"
	"time"
)

type noCallbacks struct{ native.Client }

func TestACPProcessPeer(t *testing.T) {
	if os.Getenv("GOAGENT_ACP_PEER") != "1" {
		return
	}
	s := bufio.NewScanner(os.Stdin)
	for s.Scan() {
		var m struct {
			ID     json.RawMessage
			Method string
		}
		if json.Unmarshal(s.Bytes(), &m) != nil {
			os.Exit(3)
		}
		if m.Method == "initialize" {
			fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":1,\"agentCapabilities\":{},\"authMethods\":[]}}\n", m.ID)
		}
	}
	os.Exit(0)
}
func TestDialHandshakeAndClose(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Dial(t.Context(), Options{Process: stdio.Options{Command: bin, Args: []string{"-test.run=^TestACPProcessPeer$"}, Env: append(os.Environ(), "GOAGENT_ACP_PEER=1"), Stderr: io.Discard}, Handler: noCallbacks{}, HandshakeTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if c.Connection == nil {
		t.Fatal("missing connection")
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Done():
	default:
		t.Fatal("child remains alive")
	}
}
