package connect

import (
	"context"
	"github.com/godeps/goim/remote"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// The connector tests exercise the client's journal on disk. The server peer
// lives in memory so Windows tests do not run the server's Unix file store.
type testRemoteStore struct {
	mu     sync.Mutex
	values map[string]remote.Snapshot
}

func newTestRemoteStore(t *testing.T) remote.Store {
	t.Helper()
	if runtime.GOOS != "windows" {
		s, err := remote.NewFileStore(filepath.Join(t.TempDir(), "service"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	return &testRemoteStore{values: make(map[string]remote.Snapshot)}
}
func (s *testRemoteStore) Load(_ context.Context, k string) (remote.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.values[k]
	v.Data = append([]byte(nil), v.Data...)
	return v, nil
}
func (s *testRemoteStore) CompareAndSwap(_ context.Context, k string, v uint64, b []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values[k].Version != v {
		return false, nil
	}
	s.values[k] = remote.Snapshot{Version: v + 1, Data: append([]byte(nil), b...)}
	return true, nil
}
