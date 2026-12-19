# Deploy butler on a Proxmox server

butler runs as a service in a small Debian container. Phones open
`https://butler.example.com/` (a name on your own domain), which has a free Let's Encrypt certificate that
renews itself. A valid certificate is what lets phones install the page as an app and
get notifications; a self-signed one can't do that, even after clicking through.

Nothing connects in from the internet, so CGNAT is fine:
- Let's Encrypt checks a temporary TXT record that `certbot` writes through
  Cloudflare's API.
- `butler.example.com` points at the container's home network address, which only
  works at home.

What you need:
- A domain whose DNS is at Cloudflare. Its CAA record, if any, must allow Let's Encrypt
  (`dig +short CAA example.com`).
- A router whose DNS returns private addresses for public names. Some routers block
  that (DNS rebinding protection; OpenWrt and Fritz!Box need a one-line exception).

Below, `example.com` stands for your domain and `butler.example.com` for butler's name
(`BUTLER_HOST`).

The files used here are in [`deploy/`](../deploy):

| File | Job |
| --- | --- |
| `build.sh` | Run on your computer. Packages butler as a Python wheel and gathers everything in `bin/deploy`. Needs only `python3` |
| `install.sh` | Run on the server as root. Installs Python and certbot (with its Cloudflare plugin) from Debian, creates the `butler` user and folders, installs butler in `/opt/butler` (a Python environment; its libraries come from PyPI) and its service. Safe to run again for updates |
| `new-secrets.sh` | Run once on your computer. Creates `secrets.env`, the one file with every address and secret, with a random web token, proxy key and proxy update password |
| `push-secrets.sh` | Run on your computer after every edit of `secrets.env`. Sends it over SSH to `apply-secrets` on the server |
| `apply-secrets` | On the server. Splits the file: butler's settings and secrets into `/etc/butler/secrets.env`, the Cloudflare token into `/etc/butler/cloudflare.ini`; restarts butler |
| `butler.service` | Runs butler as the `butler` user on port 443, sandboxed |
| `install-cert` | certbot's deploy hook: copies the new certificate to `/etc/butler/tls`, readable by butler |
| `secrets.env.example` | The template for `secrets.env` |

Where things live on the server:

| Path | Owner, mode | What |
| --- | --- | --- |
| `/etc/butler/secrets.env` | root, 600 | Door, LAN and proxy addresses, hostname, web token, lock (written by `apply-secrets`) |
| `/etc/butler/cloudflare.ini` | root, 600 | The Cloudflare token (written by `apply-secrets`). Only certbot reads it; butler can't |
| `/etc/butler/tls/` | root:butler | `cert.pem` (644) and `key.pem` (640) |
| `/etc/letsencrypt/` | root | certbot's account, certificates and renewal settings |
| `/var/lib/butler/` | butler, 700 | Doorbell alerts: `vapid.pem` (butler's push key) and `phones.json` (each phone's push address and name), both 600. Made by systemd. Deleting `vapid.pem` means every phone must turn alerts on again |

**Every address and secret lives in one file, `secrets.env` at the top of the butler
folder on your computer** (git-ignored), so none of them are in the repository. The server's
copies are made from it; never edit them there. To change something, edit `secrets.env`
and run `deploy/push-secrets.sh root@<server-ip>`. Keep a copy of `secrets.env` in your
password manager. Details: [secrets.md](secrets.md).

## 1. Create the container

In Proxmox, create a container (CT):
- **Template:** Debian 13.
- **Type:** unprivileged.
- **Nesting:** on (Options → Features). butler's service sandbox needs it.
- **Size:** 1 core, 512 MB of memory and 4 GB of disk are plenty.
- **Network:** the bridge on the same LAN as the door (`vmbr0`).
  - Use the wired network. It also removes the Wi-Fi packet loss and duplicates.

Then in the router, **reserve the container's address** (a DHCP reservation).
Everything below calls it `<server-ip>`.

If the Proxmox firewall is on for this container, allow from the LAN:
- TCP 443: the call page.
- UDP 5060 and 40000–40003: the door's SIP, audio and video (a second door: 5062 and
  40010–40013).
- UDP from any port: WebRTC to the phones.

And out to the ESPHome Bluetooth proxies: TCP 6053.

## 2. Add the DNS record (Cloudflare dashboard)

Go to example.com → DNS → Records → Add record:

| Field | Value |
| --- | --- |
| Type | `A` |
| Name | `butler` |
| IPv4 address | `<server-ip>` |
| Proxy status | **DNS only** (grey cloud). Cloudflare can't proxy to a home address |

Check from your computer:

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

On your computer, from the butler folder (once; it refuses to overwrite an existing file):

```bash
deploy/new-secrets.sh
```

Open `secrets.env` and set the addresses (`BUTLER_DOOR`, `BUTLER_LOCAL_IP` = `<server-ip>`,
and the proxy's) and `CLOUDFLARE_API_TOKEN`. Add the lock's three values when you have
them ([yale-lock.md](yale-lock.md)).

## 4. Build on your computer and copy to the server

From the butler folder:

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

Then, back on your computer, send the settings and secrets:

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

**Stop any other copy of butler first.** Both copies would register the same buttons with the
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
  - The token isn't written to the log. It's `BUTLER_WEB_TOKEN` in `secrets.env`.

On each phone, on home Wi-Fi, open `https://butler.example.com/?t=<token>`. There
should be no certificate warning. Then press a doorbell button.

To set up a phone for alerts:
1. Tap **Install Butler on this phone**, or Chrome's menu → *Install app*.
2. Open Butler from the home screen.
3. Tap **Turn on doorbell alerts**. Give the phone a name, which others see as "Answered by …", and allow notifications.
4. A test alert arrives within seconds; lock the phone and tap **Send a test alert** to check it arrives locked too.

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

## Ringing the Android app (Firebase)

The app rings like a call through Firebase Cloud Messaging, which is free. Set it up
once, on your computer:

1. At [console.firebase.google.com](https://console.firebase.google.com), create a
   project (for example `butler-doorbell`). Analytics and Gemini aren't needed.
2. Add an **Android** app with the package name `io.github.snap45dragon.butler`. Download
   `google-services.json` into `android/app/` (git-ignored); the app's build reads it.
   Skip the SDK steps the console shows; the project already has them.
3. **Project settings → Service accounts → Generate new private key.** This file can send
   messages to every phone with the app, so treat it like the other secrets.
4. Put it in `secrets.env` on one line, then delete the downloaded file:

   ```bash
   printf 'BUTLER_FCM_ACCOUNT=%s\n' "$(base64 < ~/Downloads/<the-key-file>.json | tr -d '\n')" >> secrets.env
   ```

5. `deploy/push-secrets.sh root@<server-ip>`. butler's log then has no
   `no BUTLER_FCM_ACCOUNT` line, and each phone that opens the app logs `ringing on for <name>`.

## A second door

butler answers up to four door stations, each with its own lock and Bluetooth proxy, and
the app shows which door is calling. For the second:

1. Connect the door station to the LAN and reserve its address. Set it up like the first
   (docs/kv8413-findings.md): private SIP on port 5065 and the buttons' room numbers.
2. In `secrets.env`, fill in the "A second door" block: `BUTLER_DOOR_2`, a name for each
   door (`BUTLER_DOOR_NAME`, `BUTLER_DOOR_2_NAME`), and the lock and proxy values.
   `BUTLER_BUTTONS` names the call buttons for both doors (e.g. one per floor).
3. Flash its proxy: `deploy/esphome/flash.sh 2`. Check its lock from your computer:
   `.venv/bin/python -m butler.try_lock --door 2`.
4. `deploy/push-secrets.sh root@<server-ip>`. butler's log then lists each door:
   `Basement: door station <ip>:5065, with a lock`.

The second door uses SIP port 5062 and media ports 40010–40013 on the server.

## Updating butler

On your computer:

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
  - Make sure butler isn't also running elsewhere.
- **butler doesn't start and the log says `No such file or directory` for
  `/etc/butler/tls/cert.pem`:** the certificate isn't there yet. Run step 6.
- **No Unlock button:** all of `BUTLER_PROXY_HOST`, `BUTLER_LOCK_ADDRESS`,
  `BUTLER_LOCK_KEY` and `BUTLER_LOCK_SLOT` must be set in `secrets.env` (then push it);
  butler refuses to start with only some of them.
- **Unlock fails:** the log says why; see [yale-lock.md](yale-lock.md#troubleshooting).
- **No "Turn on doorbell alerts" button:** butler runs without `--data` (the service
  file passes `--data /var/lib/butler`), or the page isn't opened over HTTPS on the
  certificate's name.
- **The test alert doesn't arrive:** the log shows `push to <name> (<hash>) refused: HTTP
  <status>` or `failed`. Butler needs outbound HTTPS to `fcm.googleapis.com`. On the phone, check
  that notifications for Butler are allowed and that Chrome's battery use is Unrestricted.
- **Choppy video:** see [architecture.md](architecture.md#media).
