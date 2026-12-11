package jsonl

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPeer(t *testing.T) {
	if os.Getenv("GOAGENT_TEST_PEER") != "1" {
		return
	}
	switch os.Getenv("MODE") {
	case "partial":
		fmt.Print(`{"kind":"end"}`)
	case "array":
		fmt.Println("[]")
	case "null":
		fmt.Println("null")
	case "huge":
		fmt.Println(strings.Repeat("x", MaxRecordSize+1))
	case "hang":
		time.Sleep(time.Minute)
	default:
		s := bufio.NewScanner(os.Stdin)
		for s.Scan() {
			fmt.Println(s.Text())
		}
	}
	os.Exit(0)
}
func peer(t *testing.T, mode string) *Client {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Start(t.Context(), bin, []string{"-test.run=^TestPeer$"}, t.TempDir(), append(os.Environ(), "GOAGENT_TEST_PEER=1", "MODE="+mode), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
		select {
		case <-c.Done():
		default:
			t.Error("child remains alive")
		}
	})
	return c
}
func TestRoundTripAndCancellation(t *testing.T) {
	c := peer(t, "")
	if err := c.Send(Record{"id": "one", "value": "a\u2028b"}); err != nil {
		t.Fatal(err)
	}
	got, err := c.Next(t.Context())
	if err != nil || got["value"] != "a\u2028b" {
		t.Fatalf("%v %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = c.Next(ctx); err != context.Canceled {
		t.Fatal(err)
	}
}
func TestRejectInvalidFrame(t *testing.T) {
	for _, mode := range []string{"partial", "array", "null", "huge"} {
		t.Run(mode, func(t *testing.T) {
			c := peer(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := c.Next(ctx); err == nil || err == context.DeadlineExceeded {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}
func TestCloseUnresponsive(t *testing.T) {
	c := peer(t, "hang")
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 6*time.Second {
		t.Fatal("close not bounded")
	}
}
