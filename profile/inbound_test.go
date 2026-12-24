package profile

import (
	"testing"

	"tailscale.com/util/syspolicy/pkey"
	"tailscale.com/util/syspolicy/policyclient"
	"tailscale.com/util/syspolicy/ptype"
)

type systemPolicy struct {
	policyclient.NoPolicyClient
	inbound ptype.PreferenceOption
}

func (p systemPolicy) GetPreferenceOption(key pkey.Key, defaultValue ptype.PreferenceOption) (ptype.PreferenceOption, error) {
	if key == pkey.EnableIncomingConnections {
		return p.inbound, nil
	}
	return ptype.AlwaysByPolicy, nil
}

func TestInboundPolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		system ptype.PreferenceOption
		allow  bool
		want   ptype.PreferenceOption
	}{
		{"closed", ptype.ShowChoiceByPolicy, false, ptype.NeverByPolicy},
		{"open", ptype.ShowChoiceByPolicy, true, ptype.AlwaysByPolicy},
		{"system cannot open", ptype.AlwaysByPolicy, false, ptype.NeverByPolicy},
		{"system can refuse", ptype.NeverByPolicy, true, ptype.NeverByPolicy},
	} {
		p := newInboundPolicy(tc.allow)
		p.Client = systemPolicy{inbound: tc.system}
		if got, err := p.GetPreferenceOption(pkey.EnableIncomingConnections, ptype.ShowChoiceByPolicy); err != nil || got != tc.want {
			t.Errorf("%s: policy = %v, %v; want %v", tc.name, got, err, tc.want)
		}
		if got, _ := p.GetPreferenceOption(pkey.EnableTailscaleDNS, ptype.ShowChoiceByPolicy); got != ptype.AlwaysByPolicy {
			t.Errorf("%s: another system policy was lost: %v", tc.name, got)
		}
	}
}

func TestInboundPolicyNotifies(t *testing.T) {
	p := newInboundPolicy(false)
	calls := 0
	unregister, err := p.RegisterChangeCallback("", func(change policyclient.PolicyChange) {
		calls++
		if !change.HasChanged(pkey.EnableIncomingConnections) || change.HasChangedAnyOf(pkey.ExitNodeID) {
			t.Error("change does not describe the inbound policy alone")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	p.SetAllow(false)
	p.SetAllow(true)
	if calls != 1 {
		t.Errorf("%d notifications, want 1", calls)
	}
	unregister()
	p.SetAllow(false)
	if calls != 1 {
		t.Error("notified after unregistering")
	}
}
