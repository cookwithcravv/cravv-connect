package core

import (
	"strings"
	"testing"
)

func TestMachineIDShort(t *testing.T) {
	tests := []struct {
		in   MachineID
		want string
	}{
		{"abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst", "abcdefghijklmnop"},
		{"short", "short"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := tt.in.Short(); got != tt.want {
			t.Errorf("MachineID(%q).Short() = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestLocalMachineIDs(t *testing.T) {
	if LocalA == LocalB || !IsLocal(LocalA) || !IsLocal(LocalB) {
		t.Fatalf("local ids %q %q", LocalA, LocalB)
	}
	if Mirror(LocalA) != LocalB || Mirror(LocalB) != LocalA {
		t.Fatalf("Mirror swaps: %q %q", Mirror(LocalA), Mirror(LocalB))
	}
	real := MachineID("abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst")
	if IsLocal(real) || IsLocal("") || IsLocal("local") || Mirror(real) != real {
		t.Fatal("a real machine ID is not local and mirrors to itself")
	}
	// A real machine ID is lower-case base32: a '.' keeps the local ones apart.
	for _, id := range []MachineID{LocalA, LocalB} {
		if !strings.Contains(string(id), ".") {
			t.Fatalf("%q could collide with a real machine ID", id)
		}
	}
	if LocalAlias != "local" {
		t.Fatalf("LocalAlias %q", LocalAlias)
	}
}
