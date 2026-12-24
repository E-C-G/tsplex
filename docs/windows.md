# tsplex on Windows

tsplex connects one Windows computer to several Tailscale tailnets at the same
time. It runs as the `tsplexd` Windows service with its own Wintun network
adapter, and a tray app gives you the everyday controls of the official
client.

Windows 10 (1809) or later and an Administrator account are required.

## Install

1. Download `tsplex-setup-amd64.exe` (`-arm64` for ARM processors) from the
   [latest release](https://github.com/E-C-G/tsplex/releases/latest).
2. Run it. The files are not code-signed yet, so SmartScreen shows "Windows
   protected your PC": choose **More info**, then **Run anyway**.
3. Click the tsplex icon near the clock, then **Add tailnet…**.

The installer copies the programs to `C:\Program Files\tsplex`, registers and
starts the `tsplexd` service, adds `tsplex` to the system `PATH`, allows
tsplexd's inbound UDP through Windows Defender Firewall (for direct
connections; without it traffic is relayed through DERP), and starts the tray
app. `tsplex-setup-amd64.exe /S` installs without a window.

Run a newer installer to upgrade. Your tailnets stay logged in. tsplex does not
update itself on Windows; to hear about new versions, choose **Watch** →
**Custom** → **Releases** on GitHub.

Before running a file, you can check that this repository's workflow built it,
with the [GitHub CLI](https://cli.github.com):

```powershell
gh attestation verify tsplex-setup-amd64.exe --repo E-C-G/tsplex
```

Each release also has the same files as a zip. Extract it and run
`powershell -ExecutionPolicy Bypass -File .\install.ps1`.

## Coming from tailmix

tsplex and tailmix share no name, folder, adapter or default address pool, so
they can be installed together, each with its own networks. To move the
networks you already have in tailmix instead of logging in again, tick **Take
over the networks of tailmix** in the installer (offered while tsplex has no
network of its own), or with the zip:

```powershell
powershell -ExecutionPolicy Bypass -File .\install.ps1 -ImportTailmix
```

This stops tailmix, disables its service and copies its networks into tsplex.
Both copies hold the same node keys: **never run tailmix and tsplex together
after an import**, or both lose their connections.

tailmix's files stay in place. To go back to it:

```powershell
Stop-Service tsplexd; Set-Service tsplexd -StartupType Disabled
Set-Service tailmixd -StartupType Automatic; Start-Service tailmixd
```

Once tsplex works, remove tailmix with its own `uninstall.ps1 -Purge`, which
also deletes its unencrypted copy of the keys.

## Use the tray

The tray icon is a 3×3 grid of dots. Each row stands for one of your first
three tailnets and lights up in its own colour while that tailnet is
connected. A yellow badge means a tailnet is starting or waiting for login; a
red badge means one has failed. Grey dots mean tsplex is disconnected or
the service is not running.

Click the icon for the menu:

- **Connect / Disconnect** starts or stops every enabled tailnet.
- One entry per tailnet shows its state. Its submenu has **Log in…**,
  **Copy my IP**, **Copy my name**, **Devices** (click one to copy its name),
  **Admin console**, **Enabled**, **Restart** and **Log out**.
- **Exit node** lists the exit nodes of every connected tailnet. tsplex uses
  at most one exit node at a time.
- **Add tailnet…** asks for a profile name, adds it, and opens the login page.
- **Run at login** starts the tray when you sign in.

Device names are MagicDNS names such as `nas.tail1234.ts.net`. Use names
rather than `100.x` addresses: tsplex gives every device its own local
address so that tailnets with overlapping addresses can coexist, and MagicDNS
answers with that local address.

## Use the CLI

From a new terminal:

```powershell
tsplex ts login                    # first tailnet: creates profile "default", prints a login URL
tsplex profiles add work
tsplex ts -p work login            # each further tailnet
tsplex status
```

`tsplex ts -p NAME ...` runs any `tailscale` subcommand against that tailnet;
with a single profile, `-p` can be left out. See the main README for routes,
DNS and exit nodes.

Commands that change settings require an Administrator account; an ordinary
(unelevated) terminal of an administrator is enough. Other users can read
status.

## Running next to the official Tailscale client

tsplex and the official client can be installed together:

- tsplex creates its own adapter ("tsplex") and never touches the official
  client's adapter, DNS rules, hosts-file entries or registry settings.
- tsplex's local addresses come from `100.126.0.0/16` by default (networks
  imported from tailmix keep its `100.127.0.0/16`), handed out from the start
  of the range. The official client routes each of its peers
  with a `/32` route, which wins over tsplex's range: if an official peer
  happens to have an address tsplex also handed out, that tsplex device is
  unreachable by address. Pick another pool with `tsplexd -synthetic-pool`
  (see below) if that happens.
- MagicDNS for tsplex's tailnets is served by tsplex's own resolver
  address; `100.100.100.100` stays with the official client.
- Use an exit node in only one of the two at a time.

## Incoming connections

Devices of your networks cannot connect to this computer unless you allow it,
one network at a time. Connections you open yourself, and their replies, always
work. To allow a network, tick **Allow incoming connections** in its tray
submenu, or run:

```powershell
tsplex profiles inbound work on     # or: off
```

This covers everything on the computer: Remote Desktop, file shares, local web
servers. The network's own access rules and Windows Defender Firewall still
apply on top. `tsplex ts set --shields-up` has no effect; tsplex overrides it.

## Keys

Node keys and WireGuard keys are encrypted with Windows DPAPI: a copy of the
files is useless on another computer. Keys written by tailmix or an older
tsplex are encrypted the first time the service starts, after which an older
version can no longer read them. The service encrypts for its own account
(LocalSystem), so running `tsplexd.exe` from a terminal cannot open them.

tailmix keeps its own copy in plaintext. After an import, delete it with
tailmix's `uninstall.ps1 -Purge` once tsplex works.

## Key expiry

A Tailscale or Headscale network disconnects this computer when its node key
expires, until you log in again. From 14 days before, tsplex says so in the
tray, with a Windows notification at 14 days, 3 days, 1 day and at expiry, and in
`tsplex status`. To renew the key, use **Renew login…** in the network's tray
submenu, or run:

```powershell
tsplex profiles renew work
```

The computer keeps its name and address, and stays connected meanwhile.
`tsplex profiles show work` tells when the key expires.

## Files and logs

| What | Where |
| --- | --- |
| Programs | `C:\Program Files\tsplex` |
| Service state, encrypted node keys | `%ProgramData%\tsplex` (SYSTEM and Administrators only) |
| Service log | `%ProgramData%\tsplex\tsplexd.log` |
| Tray log | `%LOCALAPPDATA%\tsplex\tray.log` |
| DNS policy (NRPT) rule IDs | `HKLM\SOFTWARE\tsplex` |
| Control pipes | `\\.\pipe\tsplex\` |

To pass extra flags to the service, change its command line, for example:

```powershell
sc.exe config tsplexd binPath= "\"C:\Program Files\tsplex\tsplexd.exe\" -synthetic-pool 100.125.0.0/24"
Restart-Service tsplexd
```

## Uninstall

Open Windows Settings → **Apps** → **Installed apps** and uninstall tsplex. It
asks whether to keep this computer's networks and keys for a later installation.

From a terminal, run `uninstall.ps1` in `C:\Program Files\tsplex`. Add `-Purge`
to also delete `%ProgramData%\tsplex`, which holds the networks and keys.

## Building from source

On Linux or macOS with Go, `curl`, `unzip` and `zip`:

```sh
scripts/windows/dist.sh            # dist/tsplex-windows-{amd64,arm64}.zip
```

The script downloads Wintun 0.14.1 from wintun.net and verifies its checksum.

On Windows, `scripts/windows/setup.ps1 dist\tsplex-windows-amd64.zip` then builds
the installer, with a pinned NSIS.

To publish a release, push a version tag on a commit of `main`. The
`windows-release` workflow tests on Windows, builds the zips and installers,
installs one, and publishes them with checksums and a build attestation:

```sh
git tag -a v0.2.0 -m v0.2.0
git push origin v0.2.0
```

A tag with a suffix, such as `v0.2.0-rc.1`, becomes a pre-release.

For development on Windows, build with `GOOS=windows go build ./cmd/...` and
run `tsplexd.exe` from an elevated terminal. Without the service, put
`wintun.dll` next to `tsplexd.exe`. Tests that listen on named pipes skip
unless the test process is elevated.

## How it works on Windows

- **Adapter.** A Wintun adapter with its own GUID. It keeps Wintun's
  "Tailscale" tunnel type, which is how Tailscale's networking code recognizes
  tunnel adapters: the per-tailnet engines bind their sockets to the physical
  default interface, so tsplex's exit-node routes cannot loop.
- **Routes.** Addresses and routes are set through the IP Helper API. Exit
  nodes use two half-default routes per address family, so the physical
  default route stays in place for the engines.
- **DNS.** tsplex writes its own NRPT rules, records them under
  `HKLM\SOFTWARE\tsplex`, and sets DNS only on its own adapter. It honours
  group-policy NRPT like the official client.
- **Processes.** One `tsplexd.exe` is the service; each Tailscale network adds
  another one. If one of them stops, only its network is interrupted, and the
  service starts it again within seconds.
- **Network changes.** After a resume or a Wi-Fi switch, tsplex checks its
  addresses, routes and DNS rules and restores what Windows dropped.
- **Control.** The daemon and each tailnet's LocalAPI listen on named pipes
  owned by Administrators. Local users may connect but cannot add pipe
  instances, and tsplex clients refuse any pipe with another owner, so a
  user cannot impersonate tsplexd by creating its pipe names first.
  Changes are authorized from the caller's Windows token: LocalSystem and
  members of Administrators.
- **Data directory.** `%ProgramData%\tsplex` must be a plain directory
  owned by Administrators or LocalSystem; tsplexd refuses a directory or
  junction that another user created in advance.
