package daemon

import (
	"testing"
)

func TestCapBuffer(t *testing.T) {
	head := &capBuffer{max: 4}
	tail := &capBuffer{max: 4, tail: true}
	for _, s := range []string{"ab", "cdef", "gh"} {
		head.Write([]byte(s))
		tail.Write([]byte(s))
	}
	if string(head.bytes()) != "abcd" || string(tail.bytes()) != "efgh" {
		t.Fatalf("head %q tail %q", head.bytes(), tail.bytes())
	}
}
