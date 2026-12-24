package main

import (
	"strings"
	"testing"
	"time"

	"github.com/maisem/tailmix/controlapi"
)

func TestKeyExpiryNotifications(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	expiry := start.Add(20 * 24 * time.Hour)
	var n keyExpiryNotifier
	check := func(left time.Duration, want string) {
		t.Helper()
		now := expiry.Add(-left)
		m := buildModel(controlapi.Status{State: "up", Profiles: []controlapi.Profile{
			{Name: "work", Enabled: true, RuntimeState: "running", KeyExpiry: expiry},
			{Name: "home", Enabled: true, RuntimeState: "running"},
		}}, nil, now)
		got := n.next(m, now)
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%v before expiry: got %q, want %q", left, got, want)
		}
		if strings.Contains(got, "home") {
			t.Errorf("notified about a key that never expires: %q", got)
		}
		if notice := m.Profiles[0].KeyNotice; strings.Contains(m.Tooltip, "work: ") != (notice != "") ||
			!strings.HasSuffix(m.Profiles[0].Title, notice) {
			t.Errorf("tooltip %q and title %q do not match notice %q", m.Tooltip, m.Profiles[0].Title, notice)
		}
	}
	const day = 24 * time.Hour
	check(20*day, "")
	check(14*day, "work: key expires in 14 days")
	check(10*day, "")
	check(3*day, "work: key expires in 3 days")
	check(3*day-time.Hour, "")
	check(day, "work: key expires in 24 hours")
	check(time.Hour, "")
	check(-time.Minute, "work: key expired")
	check(-day, "")

	// A renewed key is announced again when its own time comes.
	expiry = expiry.Add(180 * day)
	check(180*day, "")
	check(13*day, "work: key expires in 13 days")
}
