# Connect to a self-hosted relay

A relay lets people reach your server without opening a port at home. The relay passes encrypted
traffic along and cannot read it. Set one up with
[`beamfall/relay`](https://github.com/beamfall/relay), then register this server there with
`beamfall-relay add-server <hostname>`. That writes one connection file.

## Connect

Copy the connection file to this machine over SSH or another private channel. Stop the server,
connect as the user that runs it, and start it again.

If the server already uses a relay through `BEAMFALL_RELAY_` settings or `--relay-` flags, remove
those first, for example from `/etc/beamfall.env`. They take priority, and the command cannot see
the settings of a systemd service.

```sh
sudo systemctl stop beamfall.service
sudo -u beamfall /usr/local/bin/beamfall relay connect --data-dir /var/lib/beamfall - < home.json
sudo systemctl start beamfall.service
```

With Docker Compose, use a temporary container with the same volume, and the same `-f` file and
environment you start the server with:

```sh
docker compose -f packaging/compose/compose.cpu.yml stop beamfall
docker compose -f packaging/compose/compose.cpu.yml run --rm -T beamfall relay connect - < home.json
docker compose -f packaging/compose/compose.cpu.yml start beamfall
```

The command signs in to the relay before it saves anything. If the relay is not running yet, add
`--no-check`. Delete the connection file afterwards: anyone who has it can connect as this server.

A connection file is safer to handle than the one-line code from `add-server --print-code`. If you
use the code, save it in a file or pipe it in. Some terminals cut off a pasted line that long.

`beamfall relay status` shows the saved relay and hostname. The Console shows whether the running
server is connected.

## Public certificate

Beamfall apps that paired with the server at home recognise its own certificate. Browsers, Cast and
most Android playback need a publicly trusted certificate for the relay hostname. It must be issued
for the server's existing key, so start from a request made on the server, as the user that runs it:

```sh
sudo -u beamfall /usr/local/bin/beamfall relay certificate-request --data-dir /var/lib/beamfall > home.csr
```

Give `home.csr` to an ACME client that accepts a signing request, and prove control of the hostname
with a DNS challenge. The server's private key never leaves the server. Save the issued chain where
the server can read it and start the server with `BEAMFALL_RELAY_TLS_BUNDLE` set to its path. Renew
with the same request. The server picks up a replaced file without a restart.

## Guest links

A guest link lets someone with no Beamfall device play one item in a browser, with a password, until
the link expires or you stop it. Only an administrator can make one. Guest links work through the
relay even when remote enrollment is off, and they enroll nothing.

While remote enrollment is off, the server checks the link itself before it sends the password page.
A link that is wrong, expired or stopped gets no answer, so the browser reports that the site did not
respond. While remote enrollment is on, the page opens for anyone, and such a link is refused there.

Guests use an ordinary browser, so a guest link through the relay needs the
[public certificate](#public-certificate). Casting from the guest page needs it too, and works in
Chrome on a computer or an Android phone.

The relay carries every remote guest from one address. The server therefore counts wrong passwords
for each link, not for each address.

A guest link's address and the media addresses its page uses are secrets in the URL. Beamfall leaves
them out of its own logs. If you run your own reverse proxy, turn off its access log for
`/web/guest/` and `/api/media/`, or keep that log private.

## Change, back up or remove

- **Another relay or hostname:** run `connect` with the new file and `--replace`. After a hostname
  change, a public certificate for the old name no longer works: request a new one, or remove
  `BEAMFALL_RELAY_TLS_BUNDLE`.
- **Settings:** a relay endpoint set with `BEAMFALL_RELAY_ENDPOINT` or `--relay-endpoint` takes
  priority over the saved connection.
- **Backups:** an encrypted Backup Set includes the relay connection, so a restored server connects
  as the same hostname. Do not run the original and the restored copy at the same time. A
  database-only backup does not include it: before you start the restored server, run `beamfall-relay add-server <hostname> --replace` on
  the relay and connect with the new file.
- **Remove:** stop the server and run `beamfall relay disconnect`. Remove
  `BEAMFALL_RELAY_TLS_BUNDLE` if you set it: the server does not start with a relay certificate and no
  relay. Then run `beamfall-relay remove-server <hostname>` on the relay so the secret stops working.
