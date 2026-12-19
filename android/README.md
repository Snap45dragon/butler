# Butler for Android

The phone app: pairs with butler by QR code, rings like a call when someone is at the
door, and answers over WebRTC. The
contract with the server is [../docs/app-protocol.md](../docs/app-protocol.md); the plan
is [../docs/mobile-app-plan.md](../docs/mobile-app-plan.md).

## Build

Needs JDK 21 and the Android SDK (platform 37.2, build-tools 37):

```bash
brew install openjdk@21 && brew install --cask android-commandlinetools
export JAVA_HOME=/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home
sdkmanager --sdk_root=$HOME/Library/Android/sdk "platform-tools" "platforms;android-37.2" "build-tools;37.0.0"
echo "sdk.dir=$HOME/Library/Android/sdk" > local.properties
./gradlew lintDebug testDebugUnitTest assembleDebug   # app/build/outputs/apk/debug/app-debug.apk
```

## Release build (for the family's phones)

`build.sh` makes `android/butler.apk`, signed with the release key. Make the key once and
keep it, with its password, in your password manager and outside the repo: a phone only
accepts an update signed with the same key, so losing it means uninstalling and pairing
every phone again.

Use Homebrew's keytool by its full path: a plain `keytool` is macOS's stand-in, which
says "Unable to locate a Java Runtime" without a system-wide Java.

```bash
mkdir -p ~/.config/butler && /opt/homebrew/opt/openjdk@21/bin/keytool -genkeypair -keystore ~/.config/butler/release.jks -alias butler -keyalg RSA -keysize 4096 -validity 10000 -dname "CN=Butler"
```

keytool asks for a password. Then write `~/.config/butler/signing.properties` (another
path can be given in `BUTLER_SIGNING`):

```properties
storeFile=/Users/<you>/.config/butler/release.jks
storePassword=<the password>
keyAlias=butler
keyPassword=<the password>
```

Make both files readable only by you:

```bash
chmod 600 ~/.config/butler/release.jks ~/.config/butler/signing.properties
```

Then build, with `JAVA_HOME` set as above:

```bash
android/build.sh
```

It runs lint and the tests, then prints the version and the APK's checksum. The APK is
about 50 MB. Raise
`versionCode` and `versionName` in `app/build.gradle.kts` for each release. A phone with
the debug build (signed with the debug key) must uninstall it before installing this
one. Installing on phones: [../docs/install-android.md](../docs/install-android.md).

## Ringing

For ringing, put the Firebase project's `google-services.json` in `app/` first
([../docs/deploy.md](../docs/deploy.md), "Ringing the Android app"). The build reads it
into `BuildConfig` itself (no Google services plugin); without it the app builds and
works while open, and says ringing is off.

Behind an HTTPS-inspecting proxy, give Java a truststore with the proxy's root
certificate (`systemProp.javax.net.ssl.trustStore=...` in `~/.gradle/gradle.properties`,
and `SDKMANAGER_OPTS=-Djavax.net.ssl.trustStore=...` for sdkmanager).

## Code

| File | Does |
| --- | --- |
| `Pairing.kt` | reads the pairing link; keeps the token encrypted with an Android Keystore key |
| `Api.kt` | butler's HTTPS API and event stream, with the bearer token |
| `DoorCall.kt` | the WebRTC connection: microphone out (muted until talking), door audio and video in |
| `Door.kt` | app-wide state and actions (pair, answer, unlock, history); keeps the stream and a connection open while a screen is visible |
| `Status.kt` | the call, lock and history text, and which door's call to show (unit tested) |
| `Rings.kt` | which doors and buttons ring this phone (Settings); kept on the phone (unit tested) |
| `Fcm.kt` | starts Firebase, registers this phone with butler, receives the push messages |
| `Ringing.kt` | butler's push messages (unit tested); the call-style notification with Answer and Decline |
| `RingerService.kt` | plays the ringtone while it rings (a short foreground service) |
| `Tone.kt` | the ringtone this phone picked in Settings, or the phone's own |
| `MainActivity.kt` | the app: pairing, then Home, History and Settings tabs |
| `CallActivity.kt` | the call screen; shows over the lock screen, opened by the notification's Answer |
| `Home.kt`, `History.kt`, `SettingsPage.kt`, `Pair.kt` | the screens (Compose) |
| `Theme.kt`, `Parts.kt` | colours and type; shared pieces such as tap-to-unlock and the video view |

## Notes

- Local network access (`ACCESS_LOCAL_NETWORK`, in the Nearby devices group) is a runtime
  permission on Android 17 and already on Samsung's Android 16. Denied, connections to
  butler just time out. The app asks for it with the microphone wherever the phone treats
  it as a runtime permission, and shows an "Open app settings" button while it's denied.
  `targetSdk` stays 36 so stock Android 16 and 17 grant it without asking.
- Ringing is a silent call-style notification on the "Doorbell calls" channel, shown by
  `RingerService`, which plays the ringtone itself: looping, as a ringtone (ring
  volume), holding audio focus, silent or vibrate-only as the ringer mode and Do Not
  Disturb say, until answered, declined, stopped by butler, or after 70 s. Left to the
  notification's own sound (0.2.0), Android played it at varying volume. So the sound is
  picked in Butler → Settings → Ringtone (the system picker; `Tone.kt`), not in the
  system's notification settings; "Default" follows the phone's ringtone. "Test the
  ringtone" rings this phone.
- A volume key silences the ring and leaves the call showing, like a normal call: the
  call screen catches the key, and elsewhere (e.g. the notification over another app)
  `RingerService` sees the volume change, silences, and puts the volume back.
- While nobody is talking, the call connection plays and records no audio
  (`setAudioPlayout`/`setAudioRecording`): an open voice stream makes Android treat the
  phone as on a call and lower ringing and notification sounds. Android
  14+ may need "full-screen notifications" allowed for the call screen on a locked phone
  (the app shows a button); on some phones set the battery use to Unrestricted.
- A crash is saved and shown on the next start with a Share button (token blanked), so a
  phone without USB debugging can still report it.

Icons in `res/drawable/sym_*.xml` are [Material Symbols](https://github.com/google/material-design-icons) (Rounded, Apache-2.0), converted to vector drawables.
