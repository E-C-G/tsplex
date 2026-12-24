package main

import (
	"strings"
	"time"

	"github.com/maisem/tailmix/controlapi"
)

// keyExpirySteps are the times before a key expires at which the user is
// notified, from first to last.
var keyExpirySteps = []time.Duration{controlapi.KeyExpirySoon, 3 * 24 * time.Hour, 24 * time.Hour, 0}

// keyExpiryNotifier picks the networks to notify about: each one once per step.
// Starting the tray notifies again about a key that still needs attention.
type keyExpiryNotifier struct {
	notified map[string]keyExpiryStep
}

type keyExpiryStep struct {
	expiry time.Time
	step   int
}

// next returns the text to show now, or "" if there is nothing new to say.
func (n *keyExpiryNotifier) next(m trayModel, now time.Time) string {
	var lines []string
	for _, p := range m.Profiles {
		if p.KeyNotice == "" {
			continue
		}
		current := keyExpiryStep{expiry: p.KeyExpiry}
		for i, before := range keyExpirySteps {
			if p.KeyExpiry.Sub(now) <= before {
				current.step = i
			}
		}
		if last, ok := n.notified[p.Name]; ok && last.expiry.Equal(current.expiry) && last.step >= current.step {
			continue
		}
		if n.notified == nil {
			n.notified = map[string]keyExpiryStep{}
		}
		n.notified[p.Name] = current
		lines = append(lines, p.Name+": "+p.KeyNotice)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\nUse Renew login… in the tsplex menu."
}
