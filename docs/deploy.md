# Deploy butler on the Proxmox server

butler runs as a service in a small container. Phones open
`https://butler.example.com/`, which has a free Let's Encrypt certificate that
renews itself. A valid certificate is what lets phones install the page as an app and
get notifications; a self-signed one can't do that, even after clicking through.

Nothing connects in from the internet, so CGNAT is fine:
- Let's Encrypt checks a temporary TXT record that `certbot` writes through
  Cloudflare's API.
- `butler.example.com` points at the container's home network address, which only
  works at home.

Checked on 2026-11-14:
- example.com's DNS is at Cloudflare and it has no CAA record, so Let's Encrypt
  may issue for it.
- The router's DNS (192.0.2.1) returns private addresses for public names, so no
  rebinding exception is needed.

The files used here are in [`deploy/`](../deploy):

| File | Job |
| --- | --- |
| `build.sh` | Run on the Mac. Packages butler as a Python wheel and gathers everything in `bin/deploy`. Needs only `python3` |
| `install.sh` | Run on the server as root. Installs Python and certbot (with its Cloudflare plugin) from Debian, creates the `butler` user and folders, installs butler in `/opt/butler` (a Python environment; its libraries come from PyPI) and its service, and creates the settings file. Safe to run again for updates |
| `new-secrets.sh` | Run once on the Mac. Creates `secrets.env`, the one file with every secret, with a random web token, proxy key and proxy update password |
| `push-secrets.sh` | Run on the Mac after every edit of `secrets.env`. Sends it over SSH to `apply-secrets` on the server |
| `apply-secrets` | On the server. Splits the secrets: butler's into `/etc/butler/secrets.env`, the Cloudflare token into `/etc/butler/cloudflare.ini`; restarts butler |
| `butler.service` | Runs butler as the `butler` user on port 443, sandboxed |
| `install-cert` | certbot's deploy hook: copies the new certificate to `/etc/butler/tls`, readable by butler |
| `butler.env.example` | The settings, installed as `/etc/butler/butler.env` |

Where things live on the server:

| Path | Owner, mode | What |
| --- | --- | --- |
| `/etc/butler/butler.env` | root, 600 | Door address, LAN address, hostname |
| `/etc/butler/secrets.env` | root, 600 | Web token, proxy and lock (written by `apply-secrets`) |
| `/etc/butler/cloudflare.ini` | root, 600 | The Cloudflare token (written by `apply-secrets`). Only certbot reads it; butler can't |

**All secrets live in one file, `secrets.env` at the top of the butler folder on the
Mac** (git-ignored). The server's copies are made from it; never edit them there. To
change a secret, edit `secrets.env` and run `deploy/push-secrets.sh root@<server-ip>`.
Keep a copy of `secrets.env` in your password manager.
| `/etc/butler/tls/` | root:butler | `cert.pem` (644) and `key.pem` (640) |
| `/etc/letsencrypt/` | root | certbot's account, certificates and renewal settings |

## 1. Create the container

In Proxmox, create a container (CT):
- **Template:** Debian 13.
- **Type:** unprivileged.
- **Nesting:** on (Options → Features). butler's service sandbox needs it.
- **Size:** 1 core, 512 MB of memory and 4 GB of disk are plenty.
- **Network:** the bridge on the same LAN as the door (`vmbr0`, 192.0.2.x).
  - Use the wired network. It also removes the Wi-Fi packet loss seen on the Mac.

Then in the router, **reserve the container's address** (a DHCP reservation).
Everything below calls it `<server-ip>`.

If the Proxmox firewall is on for this container, allow from the LAN:
- TCP 443: the call page.
- UDP 5060 and 40000–40003: the door's SIP, audio and video.
- UDP from any port: WebRTC to the phones.

And out to the ESPHome Bluetooth proxy: TCP 6053.

## 2. Add the DNS record (Cloudflare dashboard)

Go to example.com → DNS → Records → Add record:

| Field | Value |
| --- | --- |
| Type | `A` |
| Name | `butler` |
| IPv4 address | `<server-ip>` |
| Proxy status | **DNS only** (grey cloud). Cloudflare can't proxy to a home address |

Check from the Mac:

```bash
dig +short butler.example.com
```

It should print `<server-ip>`. The name and address are public, but the address is
only reachable inside your home. The certificate also puts the name in public
certificate logs.

## 3. Create a Cloudflare API token for this one zone

Cloudflare → My Profile → API Tokens → Create Token → **Custom token**:

- **Permissions:**
  - Zone → Zone → Read
  - Zone → DNS → Edit
- **Zone Resources:** Include → Specific zone → `example.com`

certbot needs DNS Edit to write the temporary TXT record; Zone Read lets it find the zone.
The token can't touch your other domains or your account settings, and you can roll or
delete it in Cloudflare at any time. It is shown only once: put it in `secrets.env` now.

On the Mac, from the butler folder (once; it refuses to overwrite an existing file):

```bash
deploy/new-secrets.sh
```

Open `secrets.env` and set `CLOUDFLARE_API_TOKEN`. Add the lock's three values when you
have them (the README's Unlock section says where Home Assistant keeps them).

## 4. Build on the Mac and copy to the server

From the butler folder on the Mac:

```bash
deploy/build.sh
```

```bash
scp -r bin/deploy root@<server-ip>:butler-deploy
```

It works for amd64 and arm64 servers alike: butler is plain Python, and its libraries
are downloaded on the server for its own processor.

## 5. Install on the server

```bash
ssh root@<server-ip>
```

```bash
sh butler-deploy/install.sh
```

Set the container's address in the settings. The door address and hostname are already
filled in:

```bash
nano /etc/butler/butler.env
```

Then, back on the Mac, send the secrets:

```bash
deploy/push-secrets.sh root@<server-ip>
```

It should print `updated /etc/butler/secrets.env` and `updated /etc/butler/cloudflare.ini`.

## 6. Get the first certificate

`--agree-tos` accepts Let's Encrypt's subscriber agreement
(https://letsencrypt.org/repository/). No email is needed. certbot saves these settings,
the deploy hook included, and reuses them for every renewal.

```bash
certbot certonly --non-interactive --agree-tos --register-unsafely-without-email --dns-cloudflare --dns-cloudflare-credentials /etc/butler/cloudflare.ini --dns-cloudflare-propagation-seconds 30 -d butler.example.com --deploy-hook /usr/local/lib/butler/install-cert
```

It takes about a minute while the TXT record spreads. It should end with
`install-cert: installed the certificate for butler in /etc/butler/tls`. If it fails, fix
the cause before retrying: Let's Encrypt allows 5 failed checks per hour.

## 7. Start butler

**Stop butler on the Mac first.** Both copies would register the same buttons with the
door, and the door would ring whichever registered last.

```bash
systemd-analyze verify /etc/systemd/system/butler.service
```

```bash
systemctl enable --now butler.service
```

```bash
journalctl -u butler -f
```

Look for:
- `open this link to use butler: https://butler.example.com/?t=$BUTLER_WEB_TOKEN`.
- The four button registrations.
- `Bluetooth proxy connected`, if the lock is set up.
  - The token isn't written to the log. It's `BUTLER_WEB_TOKEN` in `secrets.env` on
    the Mac.

On each phone, on home Wi-Fi, open `https://butler.example.com/?t=<token>`. There
should be no certificate warning. Then press a doorbell button.

## 8. Renewal

Debian's `certbot.timer` runs `certbot renew` twice a day, at random times. certbot
renews the certificate well before it expires, runs `install-cert`, and butler picks up
the new files within 30 seconds without a restart.

This has to be automatic: certificates last 90 days today, 64 days from February 2027,
and 45 days from February 2028. To check on it:

```bash
systemctl list-timers certbot.timer
```

```bash
certbot renew --dry-run
```

The dry run renews against Let's Encrypt's test server without changing anything, so it
proves the Cloudflare token and settings still work. `journalctl -u certbot -n 20` shows
the timer's last runs.

## Updating butler

On the Mac:

```bash
deploy/build.sh && scp -r bin/deploy root@<server-ip>:butler-deploy
```

On the server, `sh butler-deploy/install.sh`. It keeps the settings, secrets and
certificate, and restarts butler on the new version.

## Troubleshooting

- **butler fails with `status=226/NAMESPACE`:** the container needs nesting for the
  service sandbox. Run `pct set <ct-id> -features nesting=1` on the Proxmox host and
  restart the container.
- **A phone can't find `butler.example.com`:** it may use **Private DNS** with a
  custom provider that hides private addresses (Settings → Network → Private DNS). Set
  it to Automatic.
- **The door doesn't ring:**
  - Check the four registrations in `journalctl -u butler`.
  - The door must reach `<server-ip>` on UDP 5060.
  - Make sure butler isn't also running on the Mac.
- **butler doesn't start and the log says `No such file or directory` for
  `/etc/butler/tls/cert.pem`:** the certificate isn't there yet. Run step 6.
- **No Unlock button:** all of `BUTLER_PROXY_HOST`, `BUTLER_LOCK_ADDRESS`,
  `BUTLER_LOCK_KEY` and `BUTLER_LOCK_SLOT` must be set in `secrets.env` (then push it);
  butler refuses to start with only some of them.
- **Unlock says the lock did not respond:** the log says why. `not in range of the
  Bluetooth proxy` means the proxy hasn't heard the lock: move the proxy closer. Home
  Assistant's own connection to the lock can also hold the lock's only Bluetooth
  connection; butler and Home Assistant shouldn't both keep the lock connected.
