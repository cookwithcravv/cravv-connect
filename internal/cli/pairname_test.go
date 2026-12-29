package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// A name that cannot be used must not cost the join code and an approval on
// Windows: it is asked for again, before any prompt.
func TestPairingAsksForAnotherNameOnWindows(t *testing.T) {
	pair := func(goos string, names ...string) (*fakeDaemon, run) {
		fd := newFakeDaemon(t)
		fd.withHello(nil, nil)
		fd.goos = goos
		fd.reply(ipc.MethodJoinStart, ipc.GateNone, ipc.PendingPeerResult{PendingID: "P1", SuggestedName: "mac", MachineID: "new"})
		fd.reply(ipc.MethodPeerList, ipc.GateNone, ipc.PeerListResult{Peers: []ipc.PeerView{
			{Alias: "mac", MachineID: "other"}, {Alias: "again", MachineID: "new"},
		}})
		fd.reply(ipc.MethodPairFinalize, ipc.GateUnlock, ipc.PairFinalizeResult{Alias: "x"})
		fd.start()
		return fd, fd.run(&fakePrompter{lines: names, passwords: []string{"pw"}}, "join", "CRAVV-7K3F-9QXM-TR2A")
	}

	fd, r := pair("windows", "", "My Mac", "a--b", "local", "mac-2")
	const taken = "Another machine is called \"mac\" already. Pick another name.\n"
	const bad = "A name has 1 to 24 characters of a-z, 0-9 and -, with a letter or digit on both sides of every -. Pick another name.\n"
	if want := taken + bad + bad + "\"local\" means this PC. Pick another name.\n"; r.code != 0 || r.stderr != want {
		t.Fatalf("%d %q", r.code, r.stderr)
	}
	calls := fd.methods()
	if n := len(slices.DeleteFunc(slices.Clone(calls), func(m string) bool { return m != ipc.MethodApprovalStart })); n != 1 {
		t.Fatalf("%d prompts: %v", n, calls)
	}
	if got := fd.params(ipc.MethodPairFinalize); got != `{"pending_id":"P1","alias":"mac-2"}` {
		t.Fatalf("finalize %s", got)
	}

	// The same machine may keep its name.
	if _, r := pair("windows", "again"); r.code != 0 || r.stderr != "" {
		t.Fatalf("paired again: %d %q", r.code, r.stderr)
	}
	// Nobody answers: it ends.
	if _, r := pair("windows", "mac"); r.code != 1 || !strings.Contains(r.stderr, "unexpected prompt") {
		t.Fatalf("no answer: %d %q", r.code, r.stderr)
	}
	// Elsewhere the daemon decides, and nothing new is asked of it.
	for _, goos := range []string{"darwin", "linux"} {
		fd, r := pair(goos, "My Mac")
		if r.code != 0 || r.stderr != "" || slices.Contains(fd.methods(), ipc.MethodPeerList) || fd.params(ipc.MethodPairFinalize) != `{"pending_id":"P1","alias":"My Mac"}` {
			t.Errorf("%s: %d %q %v", goos, r.code, r.stderr, fd.methods())
		}
	}
}
