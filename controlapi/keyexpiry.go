package controlapi

import (
	"fmt"
	"time"
)

// KeyExpirySoon is how long before its key expires a network is reported.
const KeyExpirySoon = 14 * 24 * time.Hour

// KeyExpiryNotice says when p's node key expires, or that it did, once that
// needs attention. A network whose key expired disconnects until the user logs
// in again.
func (p Profile) KeyExpiryNotice(now time.Time) (notice string, ok bool) {
	if p.KeyExpiry.IsZero() || !p.Enabled || p.Removed {
		return "", false
	}
	left := p.KeyExpiry.Sub(now)
	switch {
	case left <= 0:
		return "key expired", true
	case left > KeyExpirySoon:
		return "", false
	case left < 2*time.Hour:
		return fmt.Sprintf("key expires in %d minutes", int(left.Minutes())+1), true
	case left < 48*time.Hour:
		return fmt.Sprintf("key expires in %d hours", int(left.Hours())), true
	}
	return fmt.Sprintf("key expires in %d days", int(left.Hours()/24)), true
}
