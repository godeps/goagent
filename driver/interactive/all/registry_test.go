package all

import "testing"

func TestRegisteredDrivers(t *testing.T) {
	r := NewRegistry()
	if len(r.Names()) != 15 {
		t.Fatal(r.Names())
	}
	if _, err := r.Create("not-a-driver", nil); err == nil {
		t.Fatal("unknown driver resolved")
	}
}
