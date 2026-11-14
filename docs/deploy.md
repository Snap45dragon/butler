# Deploy butler on the Proxmox server

butler runs as a service in a small container. Phones open
`https://butler.example.com/`, which has a free Let's Encrypt certificate that
renews itself. A valid certificate is what lets phones install the page as an app and
get notifications; a self-signed one can't do that, even after clicking through.

Nothing connects in from the internet, so CGNAT is fine:
- Let's Encrypt checks a temporary TXT record that `lego` writes through Cloudflare's
  API.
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
| `build.sh` | Run on the Mac. Builds butler and lego v5.6.0 for Linux and gathers everything in `bin/deploy` |
| `install.sh` | Run on the server as root. Creates the `butler` user and folders, installs the programs and services, and creates the settings file with a random web token. Safe to run again for updates |
| `butler.service` | Runs butler as the `butler` user on port 443, sandboxed |
| `butler-cert.service`, `butler-cert.timer` | Run `lego` once a day; it renews when Let's Encrypt says it's time |
| `install-cert` | lego's deploy hook: copies the new certificate to `/etc/butler/tls`, readable by butler |
| `butler.env.example` | The settings, installed as `/etc/butler/butler.env` |

Where things live on the server:

| Path | Owner, mode | What |
| --- | --- | --- |
| `/etc/butler/butler.env` | root, 600 | Door address, LAN address, hostname, web token |
| `/etc/butler/cloudflare.env` | root, 600 | The Cloudflare token. Only lego reads it; butler can't |
| `/etc/butler/tls/` | root:butler | `cert.pem` (644) and `key.pem` (640) |
| `/var/lib/lego/` | root, 700 | lego's account and certificate store |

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

`lego` needs Zone Read to find the zone and DNS Edit to write the temporary TXT record.
The token can't touch your other domains or your account settings, and you can roll or
delete it in Cloudflare at any time. Copy it for step 5. It is shown only once.

## 4. Build on the Mac and copy to the server

From the butler folder on the Mac:

```bash
deploy/build.sh
```

```bash
scp -r bin/deploy root@<server-ip>:butler-deploy
```

For an arm64 server, build with `GOARCH=arm64 deploy/build.sh`.

## 5. Install on the server

```bash
ssh root@<server-ip>
```

```bash
sh butler-deploy/install.sh
```

Set the container's address in the settings. The door address and hostname are already
filled in, and so is a random web token:

```bash
nano /etc/butler/butler.env
```

Save the Cloudflare token without it going into the shell history:

```bash
read -rsp 'Cloudflare token: ' TOKEN && echo && (umask 077 && printf 'CLOUDFLARE_DNS_API_TOKEN=%s\n' "$TOKEN" > /etc/butler/cloudflare.env) && unset TOKEN
```

## 6. Get the first certificate

`--accept-tos` accepts Let's Encrypt's subscriber agreement
(https://letsencrypt.org/repository/). No email is needed.

```bash
lego run --path /var/lib/lego --env-file /etc/butler/cloudflare.env --accept-tos --dns cloudflare --domains butler.example.com --deploy-hook /usr/local/lib/butler/install-cert
```

It takes up to a minute while the TXT record spreads. The last line should be
`install-cert: installed the certificate for butler in /etc/butler/tls`. If it fails, fix
the cause before retrying: Let's Encrypt allows 5 failed checks per hour.

## 7. Start butler

**Stop butler on the Mac first.** Both copies would register the same buttons with the
door, and the door would ring whichever registered last.

```bash
systemd-analyze verify /etc/systemd/system/butler.service /etc/systemd/system/butler-cert.service
```

```bash
systemctl enable --now butler.service butler-cert.timer
```

```bash
journalctl -u butler -f
```

Look for:
- `certificate loaded names=[butler.example.com]`.
- The four button registrations.
- `open this link ... url=https://butler.example.com/?t=$BUTLER_WEB_TOKEN`.
  - The token isn't written to the log. It's in `/etc/butler/butler.env`:

```bash
grep BUTLER_WEB_TOKEN /etc/butler/butler.env
```

On each phone, on home Wi-Fi, open `https://butler.example.com/?t=<token>`. There
should be no certificate warning. Then press a doorbell button.

## 8. Renewal

`butler-cert.timer` runs `lego` once a day, at a random time. lego renews when Let's
Encrypt says it's time, about a third of the way before expiry. The hook installs the
new files, and butler picks them up within 30 seconds without a restart.

This has to be automatic: certificates last 90 days today, 64 days from February 2027,
and 45 days from February 2028. To check on it:

```bash
systemctl list-timers butler-cert.timer
```

```bash
journalctl -u butler-cert -n 20
```

butler also logs a daily warning once the certificate is within 14 days of expiring.
That means renewal isn't working.

## Updating butler

On the Mac:

```bash
deploy/build.sh && scp -r bin/deploy root@<server-ip>:butler-deploy
```

On the server, `sh butler-deploy/install.sh`. It keeps the settings, token and
certificate, and restarts butler on the new binary.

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
- **butler doesn't start and the log says `load certificate`:** the certificate files
  aren't there yet. Run step 6.
