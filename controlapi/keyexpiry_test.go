package controlapi

import (
	"testing"
	"time"
)

func TestKeyExpiryNotice(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for left, want := range map[time.Duration]string{
		-time.Hour:           "key expired",
		90 * time.Second:     "key expires in 2 minutes",
		5 * time.Hour:        "key expires in 5 hours",
		72 * time.Hour:       "key expires in 3 days",
		KeyExpirySoon:        "key expires in 14 days",
		KeyExpirySoon + 1:    "",
		180 * 24 * time.Hour: "",
	} {
		got, ok := Profile{Enabled: true, KeyExpiry: now.Add(left)}.KeyExpiryNotice(now)
		if got != want || ok != (want != "") {
			t.Errorf("%v left: got %q, %v, want %q", left, got, ok, want)
		}
	}
	if got, ok := (Profile{Enabled: true}).KeyExpiryNotice(now); ok {
		t.Errorf("a key that never expires: %q", got)
	}
	if got, ok := (Profile{KeyExpiry: now}).KeyExpiryNotice(now); ok {
		t.Errorf("a disabled network: %q", got)
	}
}
