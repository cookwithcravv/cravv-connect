package core

// MachineID is the lower-case, unpadded RFC 4648 base32 encoding of the
// SHA-256 of a machine's identity public key (52 characters).
type MachineID string

// Short returns the first 16 characters, used for display.
func (m MachineID) Short() string {
	if len(m) <= 16 {
		return string(m)
	}
	return string(m[:16])
}

// LocalA and LocalB are the two ends of a same-machine link: virtual peers
// that stand for this machine. The requesting session stores its link with
// peer LocalB, the accepting session with LocalA, and an envelope sent to
// one is received as coming from the other (Mirror). Neither can be a real
// machine ID, which is lower-case base32 and never contains a '.'.
const (
	LocalA MachineID = "local.a"
	LocalB MachineID = "local.b"
)

// LocalAlias is how both local peers are shown, and the machine name that
// addresses this machine's own sessions ("local/<session>"). No paired
// machine may use it as its alias.
const LocalAlias = "local"

// IsLocal reports whether id is one of the two local peers.
func IsLocal(id MachineID) bool { return id == LocalA || id == LocalB }

// Mirror returns the other end of a same-machine link: an envelope sent to
// LocalB arrives from LocalA and the other way round. Any other ID is
// returned unchanged.
func Mirror(id MachineID) MachineID {
	switch id {
	case LocalA:
		return LocalB
	case LocalB:
		return LocalA
	}
	return id
}
