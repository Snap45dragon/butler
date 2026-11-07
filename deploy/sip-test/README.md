# VoIP Gateway end-to-end test (Asterisk + Linphone)

Goal: before writing our own SIP server, prove that the KV8413 in **VoIP Gateway**
(standard SIP) mode gives **two-way audio**, using off-the-shelf parts:

- **Asterisk 22** (open-source phone server) in Docker on the Proxmox host
- **Linphone** (free, open-source SIP app) on an Android phone

This is a throwaway test. Nothing here becomes part of the product.

## 0. Before you start: back up the station

Station web UI → System and Maintenance → Maintenance → **Backup and Reset → Export**
(device parameters). With this you can undo every station change below.

## 1. Start Asterisk on the Proxmox host

Use a Linux VM or LXC with Docker on the same LAN as the door station. Copy this folder
there, then:

```bash
cp pjsip.conf.example pjsip.conf
```

Generate two passwords and put them in `pjsip.conf` in place of `CHANGE_ME_DOOR` and
`CHANGE_ME_PHONE`:

```bash
openssl rand -hex 12
```

```bash
docker compose up -d
```

Open the Asterisk console (keep it open during the test):

```bash
docker exec -it butler-sip-test asterisk -rvvv
```

Useful console commands:

| Command | Shows |
| --- | --- |
| `pjsip show contacts` | Who is registered (`door`, `phone`) |
| `pjsip set logger on` | Every SIP message |
| `rtp set debug on` | RTP packets both ways (very noisy; turn off with `rtp set debug off`) |
| `core show channels` | Active calls |

## 2. Station: VoIP Gateway

Station web UI → System Configuration → Network → Device Access → **VoIP** (manual
p.43):

- Enable VoIP Gateway: **on**
- Server IP: the Asterisk host's LAN IP. Server Port: `5060`
- Register User Name: `door`. Registration Password: the door password from `pjsip.conf`
- Expiry Time: **15 min** (the minimum)
- P2P: off

Save, then check that *Online Status* shows registered. In the Asterisk console,
`pjsip show contacts` should list `door` as **Avail**.

## 3. Station: buttons to SIP numbers

Video Intercom → Call Parameters (manual p.55):

- **Number Settings:** add rooms with SIP numbers `101`, `102`, `103` and `600`
  (600 is the echo test).
- **Press Button to Call:** button 1 → room with SIP number 101, button 2 → 102,
  button 3 → 103, button 4 → 600.

The exact UI wording may differ. Screenshots of both pages help me record what the
villa firmware allows.

## 4. Phone: Linphone

Install **Linphone** from the Play Store. Choose *Use SIP account*:

- Username: `phone`. Password: the phone password from `pjsip.conf`
- Domain: the Asterisk host's LAN IP. Transport: **UDP**

Keep the phone on home Wi-Fi. `pjsip show contacts` should now list `phone` as **Avail**.

## 5. Tests (in this order)

| # | Do | Pass if |
| --- | --- | --- |
| T1 | Registration (steps 2 and 4) | `door` and `phone` both Avail |
| T2 | **Press button 4** (echo, 600) and talk at the door | You hear **your own voice from the door speaker**. This proves the station plays SIP audio, which was the problem in private mode |
| T3 | Press button 1, answer in Linphone, talk both ways | Both sides hear each other. Console shows `Door button dialled 101` |
| T4 | Press buttons 2 and 3 | Linphone shows "Door 102" / "Door 103" (each button dials its own number) |
| T5 | During a call, hang up in Linphone | The station ends the call |
| T6 | During a call, press a button at the door | The Linphone call ends |
| T7 | Press a button and don't answer | Phone stops ringing after ~65 s; console shows `DIALSTATUS` NOANSWER or CANCEL |
| T8 | During a call, open the doorbell's go2rtc stream (video only, no talk) | Video keeps working during the SIP call |

Note anything odd at the door (beeps, messages on the station screen).

If T2 fails, run T3 anyway with `pjsip set logger on` and `rtp set debug on`, and save
the console output.

## 6. Afterwards

- Stop Asterisk: `docker compose down`
- To go back to the old setup: disable VoIP Gateway, or restore the backup from step 0.
- Leave the station in VoIP mode if T1 to T4 pass: that is the mode we would build for.
