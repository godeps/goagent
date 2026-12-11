package all

import "testing"

func TestRegisteredDrivers(t *testing.T) {
	r := NewRegistry()
	if len(r.Names()) != 15 {
		t.Fatal(r.Names())
	}
	if _, err := r.Create("iflow", nil); err == nil {
		t.Fatal("retired driver resolved")
	}
	if _, err := r.Create("not-a-driver", nil); err == nil {
		t.Fatal("unknown driver resolved")
	}
}

func TestCatalogMatchesRegistry(t *testing.T) {
	catalog := Catalog()
	names := NewRegistry().Names()
	if len(catalog) != len(names) {
		t.Fatal("catalog and registry drift")
	}
	live := 0
	for i, info := range catalog {
		if info.Name != names[i] {
			t.Fatal("catalog and registry drift")
		}
		if info.Evidence == EvidenceLiveResume {
			live++
		}
		if info.Name == "iflow" {
			t.Fatal("retired driver present")
		}
	}
	if live != 3 {
		t.Fatal("unexpected live evidence count")
	}
	catalog[0].Name = "mutated"
	if Catalog()[0].Name == "mutated" {
		t.Fatal("catalog is mutable")
	}
}
