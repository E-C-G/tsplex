# Install tsplex on Linux

You need systemd, root access, Go, `make` and a checkout of this repository. No
release exists yet, so there is nothing to download.

## Do this

1. Disconnect the regular Tailscale client. It competes with tsplex for
   routes and DNS, so tsplex does not work properly while it is connected:

   ```sh
   sudo tailscale down
   ```

   It stays down after a reboot. To remove it completely instead, run
   `sudo systemctl disable --now tailscaled`. `tsplex status`
   warns while another Tailscale client is connected.

2. Build, install and start the service:

   ```sh
   sudo make install-systemd
   ```

3. Log in to your first tailnet:

   ```sh
   sudo tsplex ts login
   ```

   Open the login link it prints. tsplex creates a profile named `default`.

4. Check it:

   ```sh
   tsplex status
   tsplex ts status
   ```

If `default` is listed and the second command shows the tailnet, you are done.
To connect another tailnet, run `sudo tsplex profiles add work` and then
`sudo tsplex ts -p work login`.

The installer enables `tsplexd` at boot and starts it immediately. It keeps
state in `/var/lib/tsplex` and runtime sockets in `/run/tsplex`.

## If something goes wrong

Check the service, then follow its logs:

```sh
sudo systemctl status tsplexd
sudo journalctl -u tsplexd -f
```

Restart it after fixing the problem:

```sh
sudo systemctl restart tsplexd
```

## Updates

tsplex does not update itself. Run `sudo make install-systemd` from a newer
checkout to upgrade.

## Change daemon flags

Most users can skip this section. Run:

```sh
sudo systemctl edit tsplexd
```

Add a drop-in such as:

```ini
[Service]
Environment="TSPLEXD_FLAGS=-synthetic-pool=10.250.0.0/16 -verbose"
```

Then apply it:

```sh
sudo systemctl restart tsplexd
```

The service already sets the state path and socket directory. Development and
packaging options are documented in [DEVELOPMENT.md](../DEVELOPMENT.md).
