# Secrets and site settings

Every address and secret butler needs lives in **one file on your computer: `secrets.env`** at
the top of the butler folder. Git ignores it and it's readable only by you, so nothing
private is in the repository. Everything else is made from it:

```
secrets.env (your computer, the original)
├── push-secrets.sh ──SSH──▶ apply-secrets (server)
│                               ├── /etc/butler/secrets.env   BUTLER_* lines, loaded by butler.service
│                               └── /etc/butler/cloudflare.ini the Cloudflare token, read only by certbot
└── flash.sh ──▶ ESPHome ──▶ the Bluetooth proxy's firmware (its address, gateway, key, OTA password)
```

Never edit the copies on the server: the next push overwrites them.

## What's in it

The template, with a comment on every line, is
[`deploy/secrets.env.example`](../deploy/secrets.env.example).

| Variable | What | Goes to |
| --- | --- | --- |
| `BUTLER_DOOR` | The door's SIP server, `<door-ip>:5065` | butler |
| `BUTLER_LOCAL_IP` | The server's LAN address | butler |
| `BUTLER_HOST` | The certificate's name, e.g. `butler.example.com` | butler |
| `BUTLER_PROXY_HOST` | The Bluetooth proxy's static address | butler, proxy firmware |
| `PROXY_GATEWAY` | The router, the proxy's gateway and DNS | proxy firmware |
| `PROXY_NAME`, `PROXY_FRIENDLY_NAME` | The proxy's device name and display name (optional) | proxy firmware |
| `PROXY_WIFI_SSID`, `PROXY_WIFI_PASSWORD` | The home Wi-Fi, for a proxy on Wi-Fi only (`flash.sh --wifi`) | proxy firmware |
| `BUTLER_WEB_TOKEN` | The secret the apps pair with (in the pairing QR code) | butler |
| `CLOUDFLARE_API_TOKEN` | certbot's DNS token ([deploy.md](deploy.md), step 3) | certbot only |
| `BUTLER_PROXY_KEY` | The proxy's API encryption key | butler, proxy firmware |
| `PROXY_OTA_PASSWORD` | The proxy's firmware-update password | proxy firmware |
| `BUTLER_LOCK_ADDRESS`, `BUTLER_LOCK_KEY`, `BUTLER_LOCK_SLOT` | The Yale lock ([yale-lock.md](yale-lock.md)); all three or none | butler |

One `KEY=value` per line, with no spaces or quotes around the value (except a quoted
`PROXY_FRIENDLY_NAME`, `PROXY_WIFI_SSID` or `PROXY_WIFI_PASSWORD`, which only the proxy's
flash reads).

## First time

1. Create the file. It fills in a random web token, proxy key and OTA password, and
   refuses to overwrite an existing file:

   ```bash
   deploy/new-secrets.sh
   ```

2. Open `secrets.env` and fill in the addresses and `CLOUDFLARE_API_TOKEN`. Add the lock's
   three values when you have them.
3. After `install.sh` has run on the server, send it:

   ```bash
   deploy/push-secrets.sh root@<server-ip>
   ```

   It prints `updated /etc/butler/secrets.env` (and `cloudflare.ini` when the token is
   set). It changes nothing if `BUTLER_DOOR`, `BUTLER_LOCAL_IP` or `BUTLER_WEB_TOKEN` is
   empty.

4. Flash the proxy, which reads its address, gateway, key and password from the file:

   ```bash
   deploy/esphome/flash.sh
   ```

## Changing something

Edit `secrets.env`, then:

| You changed | Run |
| --- | --- |
| Anything butler or certbot uses | `deploy/push-secrets.sh root@<server-ip>` (restarts butler) |
| `BUTLER_PROXY_HOST`, `PROXY_GATEWAY`, `BUTLER_PROXY_KEY` or `PROXY_OTA_PASSWORD` | `deploy/esphome/flash.sh`, then `push-secrets.sh` |

- **Lock out every phone:** set a new `BUTLER_WEB_TOKEN` (`openssl rand -hex 16`) and push.
  Every phone must pair again.
- **New proxy key:** flash over the network as usual, then push so butler gets it too.
- **New OTA password:** the running proxy only accepts the old one, so flash this change
  over USB.
- **New proxy address:** the upload goes to the address in the file, which the proxy
  doesn't have yet. Point it at the old one: `deploy/esphome/flash.sh --device <old-ip>`.
- **New Cloudflare token:** push; certbot uses it at the next renewal. Check with
  `certbot renew --dry-run` on the server.

## Keeping it safe

- Keep a copy of `secrets.env` in your password manager. It's the only original: the
  proxy's key can't be read back from the device, and the web token is in every paired
  phone.
- Don't paste values into chats, issues or commands with the value inline; edit the file.
- If the file is lost: run `new-secrets.sh` again, fill it in, push, and reflash the proxy
  over USB. Phones must pair again, and the lock values come from Yale again
  ([yale-lock.md](yale-lock.md)).
