//go:build darwin || linux || windows

package dns

import (
	"fmt"
)

// StartService starts Tailmix's packet DNS service and installs its DNS configuration in the host OS.
func StartService(cfg ServiceConfig) (Service, error) {
	runtime := newServiceRuntime(cfg.Logf)
	osConfigurator, err := newPlatformOSConfigurator(runtime.logf, runtime.health, runtime.bus, runtime.knobs, cfg.TunName)
	if err != nil {
		_ = runtime.close()
		return nil, fmt.Errorf("create %s DNS configurator: %w", platformGOOS, err)
	}
	return startManagedService(cfg, runtime, resolverIPConfigurator{
		OSConfigurator: platformOSConfigurator(osConfigurator),
		resolverIP:     cfg.ResolverIP,
	}, platformGOOS)
}
