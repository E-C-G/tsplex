# tsplex

tsplex connects one computer to several Tailscale or Headscale networks at the
same time, each under your own identity. Each network gets its own profile, and
you choose which routes, exit node, and DNS each one provides.

It starts from [tailmix](https://github.com/maisem/tailmix) by Maisem Ali and
its [Windows port](https://github.com/ojkaas/tailmix) by Olaf van der Kaa, both
under the BSD 3-Clause license; their history is kept in this repository. The
Go module path and the source directories keep the tailmix names, so that
upstream changes stay easy to merge.

Windows comes first; no release exists yet. See the
[Windows guide](docs/windows.md).

## Differences from tailmix

- **Its own identity.** Programs, service, network adapter, folders, registry
  key, pipes and default address pool all differ from tailmix, so both can be
  installed on one computer. Do not enroll tsplex by copying tailmix's state
  while tailmix runs; use the
  [import](docs/windows.md#coming-from-tailmix) instead.
- **Closed by default.** Devices of a network cannot connect to this computer
  until you allow that network: `tsplex profiles inbound <profile> on`.
- **Encrypted keys on Windows**, with DPAPI.
- **Stricter separation.** A network's exit node cannot pose as a device of
  another network.
- **One process per network.** A network that fails or is stopped by its control
  server no longer takes the others down, and restarts by itself.
- **Key expiry warnings**, with a renewal that keeps the network connected.
- **Names that point at a device's address** work, including Headscale's
  `extra_records`.
- **No update server.** tsplex never contacts tailmix.net.

## Windows port: what changed

- **Runs as a Windows service.** `tsplexd` registers with the Service
  Control Manager, restarts after failures, and keeps its state and log in
  `%ProgramData%\tsplex`, restricted to SYSTEM and Administrators.
- **Own Wintun adapter.** A `tsplex` network adapter with its own GUID, set
  up through the IP Helper API, including exit-node routes that cannot loop.
- **Runs next to the official Tailscale client.** tsplex never touches the
  official client's adapter, DNS (NRPT) rules, hosts file or registry, and
  leaves `100.100.100.100` to it. Tailscale's own Windows TUN and DNS code
  would have collided with the installed client, so tsplex has its own.
- **Tray app.** `tsplex-tray` gives the official client's everyday
  controls: connect, log in per tailnet, copy addresses and device names,
  pick an exit node from any tailnet, add a tailnet, run at login. Its 3×3
  dot icon lights one coloured row per connected tailnet.
- **Named-pipe control.** The daemon and each tailnet's LocalAPI listen on
  Administrator-owned named pipes. Changes require an Administrator account
  (an unelevated session is enough); clients refuse pipes another user
  created, and the pipes cannot be hijacked with extra instances.
- **Windows-correct LocalAPI.** Profile LocalAPIs bypass Tailscale's
  multi-user Windows server, which would otherwise log tsplex's engines out
  whenever the CLI or tray connected.
- **Packaging.** `make windows-dist` builds per-architecture zips with the
  checksum-verified Wintun DLL and `install.ps1` / `uninstall.ps1`; CI gains a
  `windows-latest` job.

tsplex is an independent project and is not affiliated with, sponsored by, or
endorsed by Tailscale Inc. Tailscale is a registered trademark of Tailscale
Inc.

## Install

1. Disconnect the regular Tailscale client. It competes with tsplex for
   routes and DNS, so tsplex does not work properly while it is connected.
   On Windows this is not needed; see
   [running next to the official client](docs/windows.md#running-next-to-the-official-tailscale-client).

   - macOS: choose **Disconnect** in the Tailscale menu bar app.
   - Linux: `sudo tailscale down`. It stays down after a reboot. To remove it
     completely instead, run `sudo systemctl disable --now tailscaled`.

   `tsplex status` warns while another Tailscale client is connected.

2. Install and start tsplex. On Windows, follow the
   [Windows guide](docs/windows.md#install). On Linux with systemd, build it
   from a checkout:

   ```sh
   sudo make install-systemd
   ```

3. Log in to your first tailnet and open the link it prints:

   ```sh
   sudo tsplex ts login
   ```

   tsplex creates a profile named `default` for it.

4. Check it:

   ```sh
   tsplex status
   ```

   You are done when `default` is listed as running.

For Linux prerequisites and troubleshooting, see the
[Linux guide](docs/linux-install.md).

## Add another tailnet

```sh
sudo tsplex profiles add work
sudo tsplex ts -p work login
```

`tsplex ts` uses the only profile when there is one; with several, choose one
with `-p`. Rename the first profile with
`sudo tsplex profiles rename default home`.

## Routes and exit nodes

For each destination, tsplex uses the first match:

1. **Peers** are reached through the tailnet they belong to.
2. **Subnet routes** you accepted; the most specific one wins.
3. **The exit node**, if you selected one.
4. Otherwise, your normal network.

No subnet routes are accepted until you ask:

```sh
tsplex routes list --available                         # what each tailnet advertises
sudo tsplex routes set -p work --accept-all=true       # accept all of work's routes
sudo tsplex routes bind -p lab 10.20.0.0/16            # pin one prefix to lab
```

A pinned prefix overrides accept-all. If two tailnets advertise the same prefix
under accept-all, neither is used until you pin one.

Select one exit node from any tailnet:

```sh
tsplex exit-node list                                  # or: --filter Canada
sudo tsplex exit-node set -p home gateway
sudo tsplex exit-node clear
```

`gateway` may be a short hostname, full DNS name, stable node ID, or Tailscale
IP.

## DNS

Each tailnet's MagicDNS names work automatically. The exit node's tailnet
answers names no other route covers.

Use short names such as `ssh mybox` by adding a tailnet's MagicDNS suffix as a
search domain. `tsplex dns search list` shows each profile's suffix:

```sh
sudo tsplex dns search add example.ts.net
```

Add one suffix per tailnet; earlier entries win when a short name exists in
more than one.

Send another DNS suffix to a tailnet, optionally as a search domain too:

```sh
sudo tsplex dns routes bind -p work corp.example.com
sudo tsplex dns search add corp.example.com
sudo tsplex dns routes set -p work --accept-all=true   # or accept all of work's DNS routes
```

## Overlapping addresses

Two tailnets can use the same `100.x` address. tsplex gives every node and
Tailscale Service a stable local address from `100.126.0.0/16` (and
`fd74:7370:6c78::/56` for IPv6), and rewrites packets as they enter and leave
each tailnet. MagicDNS names resolve to these local addresses, so connect by
name. Inside each tailnet, your machine still uses its own Tailscale address,
so ACLs work as usual.

## Everyday commands

```sh
tsplex status                     # what is running and selected
tsplex ts -p work ping printer    # any Tailscale CLI command, per profile
sudo tsplex ts -p work set --ssh  # enable Tailscale SSH for one profile
sudo tsplex down                  # pause every profile; survives reboots
sudo tsplex up                    # resume them
tsplex help                       # every command
```

Read-only commands work without `sudo`. Policy changes apply immediately
without restarting other profiles.

## Updates

New versions are on the
[releases page](https://github.com/E-C-G/tsplex/releases).
tsplex does not update itself and has no update server; the `tsplex update`
commands report that. Install a newer version over the old one to upgrade.

## Shell completion

Load completions in your shell:

```sh
source <(tsplex completion bash)     # Bash
source <(tsplex completion zsh)      # Zsh
tsplex completion fish | source      # fish
```

For PowerShell, run
`tsplex completion powershell | Out-String | Invoke-Expression`.

## Documentation

- [Linux guide](docs/linux-install.md)
- [Windows guide: install, tray app, coexistence](docs/windows.md)
- [Command reference: profiles, routes, exit nodes, DNS](docs/profile-management.md)
- [Control API event stream](docs/control-events.md)
- [Raw WireGuard profiles](docs/wireguard.md)
- [Architecture](docs/architecture.md)
- [Development](DEVELOPMENT.md)

## License

BSD 3-Clause; see [LICENSE](LICENSE). The forks under [`tsnet/`](tsnet/README.md)
and [`netns/`](netns/README.md) keep Tailscale's copyright and licenses. The Go
dependency license report is in [licenses/](licenses/README.md).
