# Butler for Android

The phone app: pairs with butler by QR code, then answers the door over WebRTC. The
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

Behind an HTTPS-inspecting proxy, give Java a truststore with the proxy's root
certificate (`systemProp.javax.net.ssl.trustStore=...` in `~/.gradle/gradle.properties`,
and `SDKMANAGER_OPTS=-Djavax.net.ssl.trustStore=...` for sdkmanager).

## Code

| File | Does |
| --- | --- |
| `Pairing.kt` | reads the pairing link; keeps the token encrypted with an Android Keystore key |
| `Api.kt` | butler's HTTPS API and event stream, with the bearer token |
| `DoorCall.kt` | the WebRTC connection: microphone out (muted until talking), door audio and video in |
| `CallModel.kt` | screen state; keeps the stream and a connection open while the app is in front |
| `Status.kt` | the call and lock text (unit tested) |
| `MainActivity.kt` | the pairing and call screens (Compose) |

## Notes

- Local network access (`ACCESS_LOCAL_NETWORK`, in the Nearby devices group) is a runtime
  permission on Android 17 and already on Samsung's Android 16. Denied, connections to
  butler just time out. The app asks for it with the microphone wherever the phone treats
  it as a runtime permission, and shows an "Open app settings" button while it's denied.
  `targetSdk` stays 36 so stock Android 16 and 17 grant it without asking.
- A crash is saved and shown on the next start with a Share button (token blanked), so a
  phone without USB debugging can still report it.
