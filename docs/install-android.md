# Install Butler on an Android phone

For whoever sets up the family's phones. About five minutes per phone, at home on the
Wi-Fi. You need `butler.apk` (built with `android/build.sh`, see
[android/README.md](../android/README.md)) and a terminal on the server for the pairing
code.

## 1. Install the app

1. Send `butler.apk` to the phone: Quick Share, a USB cable, or a cloud drive. The file
   holds no secrets; pairing (step 2) is what lets a phone answer and unlock.
2. Open it on the phone and tap **Install**.
   - If Android asks, allow **Install unknown apps** for the app you opened it from
     (My Files, Files, Chrome or Drive).
   - Play Protect may say the app is from an unknown developer: **More details →
     Install anyway**.
   - "App not installed" or "conflicts with an existing package": an earlier test copy
     is on the phone. Uninstall Butler, install again, and pair again (see "Moving from
     the test app" below).

## 2. Pair it with butler

On the server, show the pairing code:

```bash
set -a; . /etc/butler/secrets.env; /opt/butler/bin/python -m butler.pair
```

On the phone, open Butler, tap **Pair with butler**, scan the code, and give the phone a
name. Others see it as "Answered by <name>". The code can answer and unlock the door: show
it only to phones you trust, and close the terminal afterwards.

## 3. Allow what it asks for

- **Notifications:** Allow. This is how the phone rings.
- **Microphone:** Allow, to talk to the visitor.
- **Nearby devices** (Samsung): Allow. Without it the app can't reach butler on the Wi-Fi
  and keeps saying it's connecting. Samsung may never ask: if Butler keeps connecting,
  turn it on in Settings → Apps → Butler → Permissions → Nearby devices.
- **Full-screen calls:** if Butler → Settings shows this item, tap it and allow it, so a
  locked phone shows the call screen.
- **Battery:** Settings → Apps → Butler → Battery → **Unrestricted**. On Samsung, also
  make sure Butler isn't under Battery → Background usage limits → Sleeping apps.

## 4. Choose what rings and test it

1. In Butler → **Settings → Ringing**, turn each door on or off and pick the floors that
   should ring this phone. Visitors for other floors still show up in History.
2. **Ringtone** picks the sound for doorbell calls on this phone; **Default** follows the
   phone's own ringtone. Change it here, not in the system's notification settings: the
   app plays the sound itself.
3. **Test the ringtone** rings the phone at the ring volume.
4. Lock the phone and press a doorbell button at the door. The phone should ring like a
   call within a few seconds.

## When someone rings

The ringing screen shows a photo from the door's camera once butler has it (set
`BUTLER_CAMERA_USER` and `BUTLER_CAMERA_PASSWORD`), with **Decline** (this
phone stops ringing), **Unlock** and **Answer**. Unlock opens the door without talking
and ends the call on every phone; on a locked phone it asks for the phone's own unlock
first.

## Moving from the test app

A phone that had the test build (`butler-debug.apk`) can't install `butler.apk` over it:
the two are signed with different keys. Uninstall Butler first (long-press the icon →
Uninstall), install `butler.apk`, then do steps 2 to 4 again: pair, allow the
permissions, and pick the doors and floors. butler drops the old copy at the next ring.

## Later

- **Updating:** install the newer `butler.apk` over the old one. Pairing and settings
  stay. This works only for APKs built with the same release key (android/README.md).
- **A phone is sold or given away:** Butler → Settings → **Unpair this phone**, then
  uninstall.
- **A phone is lost:** set a new `BUTLER_WEB_TOKEN` in `secrets.env` and push it
  ([secrets.md](secrets.md)). That unpairs every phone; pair the others again.

## If it doesn't ring

- Check Butler → Settings → Ringing: the door's switch and the visitor's floor must be on.
- The phone needs the internet (not only the home Wi-Fi) for the ring to arrive:
  Firebase delivers it.
- The ringtone follows the ring volume, silent mode and Do Not Disturb, like a phone
  call. A volume key silences it and leaves the call on screen.
- On the server, `journalctl -u butler` shows `ringing on for <name>` when the phone
  registers, and `sending ring to N phone(s)` for each visitor.
