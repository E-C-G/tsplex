package profile

import (
	"sync"

	"tailscale.com/util/syspolicy/pkey"
	"tailscale.com/util/syspolicy/policyclient"
	"tailscale.com/util/syspolicy/ptype"
)

// inboundPolicy decides whether peers may open connections to this computer.
//
// It is a system policy rather than the shields-up preference because the
// engine forces policies on every preference change. A preference would fall
// back to Tailscale's default, open, whenever "ts login" starts a fresh
// Tailscale profile or "ts up --reset" runs.
//
// All other policies come from the wrapped client.
type inboundPolicy struct {
	policyclient.Client

	mu        sync.Mutex
	allow     bool
	callbacks map[int]func(policyclient.PolicyChange)
	nextID    int
}

func newInboundPolicy(allow bool) *inboundPolicy {
	return &inboundPolicy{
		Client:    policyclient.Get(),
		allow:     allow,
		callbacks: map[int]func(policyclient.PolicyChange){},
	}
}

// SetAllow changes the policy and returns once the engine applied it.
func (p *inboundPolicy) SetAllow(allow bool) {
	p.mu.Lock()
	if p.allow == allow {
		p.mu.Unlock()
		return
	}
	p.allow = allow
	var callbacks []func(policyclient.PolicyChange)
	for _, cb := range p.callbacks {
		callbacks = append(callbacks, cb)
	}
	p.mu.Unlock()
	for _, cb := range callbacks {
		cb(inboundPolicyChange{})
	}
}

// GetPreferenceOption implements [policyclient.Client]. When tsplex allows
// inbound connections, an administrator's own policy can still refuse them.
func (p *inboundPolicy) GetPreferenceOption(key pkey.Key, defaultValue ptype.PreferenceOption) (ptype.PreferenceOption, error) {
	if key != pkey.EnableIncomingConnections {
		return p.Client.GetPreferenceOption(key, defaultValue)
	}
	p.mu.Lock()
	allow := p.allow
	p.mu.Unlock()
	if !allow {
		return ptype.NeverByPolicy, nil
	}
	if system, err := p.Client.GetPreferenceOption(key, ptype.AlwaysByPolicy); err == nil && system.IsNever() {
		return ptype.NeverByPolicy, nil
	}
	return ptype.AlwaysByPolicy, nil
}

// HasAnyOf implements [policyclient.Client].
func (p *inboundPolicy) HasAnyOf(keys ...pkey.Key) (bool, error) {
	for _, key := range keys {
		if key == pkey.EnableIncomingConnections {
			return true, nil
		}
	}
	return p.Client.HasAnyOf(keys...)
}

// RegisterChangeCallback implements [policyclient.Client].
func (p *inboundPolicy) RegisterChangeCallback(uid string, cb func(policyclient.PolicyChange)) (func(), error) {
	unregister, err := p.Client.RegisterChangeCallback(uid, cb)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	id := p.nextID
	p.nextID++
	p.callbacks[id] = cb
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.callbacks, id)
		p.mu.Unlock()
		unregister()
	}, nil
}

// inboundPolicyChange reports a change of the inbound policy alone.
type inboundPolicyChange struct{}

func (inboundPolicyChange) HasChanged(key pkey.Key) bool {
	return key == pkey.EnableIncomingConnections
}

func (c inboundPolicyChange) HasChangedAnyOf(keys ...pkey.Key) bool {
	for _, key := range keys {
		if c.HasChanged(key) {
			return true
		}
	}
	return false
}
