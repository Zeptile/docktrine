package wgnet

import "time"

// With a 25-second keepalive WireGuard renews a handshake every two
// minutes, so a member is up while its last one is under StaleAfter old.
const (
	StaleAfter = 3 * time.Minute
	DownAfter  = 10 * time.Minute
)

// HandshakeStatus is a node's or Docktrine's status from its last
// handshake with the gateway. A member being removed stays leaving, and
// one that never shook hands stays joining. Intermittent members are
// asleep instead of stale or down. The gateway's own status comes from
// its agent answering, not from here.
func HandshakeStatus(current string, last *time.Time, intermittent bool, now time.Time) string {
	if current == StatusLeaving || current == StatusExpired {
		return current
	}
	if last == nil || last.IsZero() {
		if intermittent && current != StatusJoining {
			return StatusAsleep
		}
		if current == "" || current == StatusJoining {
			return StatusJoining
		}
		// Had a handshake once; the gateway lost it (restarted)
		return StatusDown
	}
	age := now.Sub(*last)
	switch {
	case age < StaleAfter:
		return StatusUp
	case intermittent:
		return StatusAsleep
	case age < DownAfter:
		return StatusStale
	default:
		return StatusDown
	}
}
