# Services for Android

A native Kotlin / Jetpack Compose client for an existing Services server. It does not embed the web dashboard, run Docker locally, or ship demo inventory. Requires Android 8.0 (API 26) or newer and a Services server account. HTTPS is recommended; explicit HTTP origins are accepted for privately managed servers.

## Experience

- Project-first Monitor with search, All / Updates / Attention filters, publisher attention independent of container health, and project/container detail pages.
- Overview and scoped Logs detail tabs. Logs use opaque server cursors, bounded history, upward loading, paused live follow, explicit reset/rotation errors and source warnings. Leaving the screen cancels its reads.
- Activity shows server operations and monitor events. Reviewing a project checks the registry without changing containers; approval submits only the exact displayed service references and digests. A server without fresh review support cannot accept updates from this app. If acceptance is uncertain, inspect Activity before starting a new review; the app does not resubmit.
- Publishers exposes identity, publication and reconciliation status. Provisioning, approvals, repair and deletion remain in web management.
- Settings starts with Current Version before Connection. Updates use explicit Check now → Download update → Install update, grouped source-derived What’s new and nested Commit details. No automatic download/install. Android keeps the final installation consent.

Server sessions are separate from the app-update transport. Passwords are used only for login, not stored. Session cookies are encrypted with an Android Keystore key in private preferences, and backup is disabled. Failed replacement login preserves the existing connection. A 401 invalidates the old client and clears its inventory/session; stale screens cannot perform operations against a replacement server.

## Build and test

Use JDK 21, Android SDK 36 and build tools 36.0.0. The checked-in wrapper pins Gradle. Run from the repository root:

```sh
node --test apps/android/validation/*.test.mjs
bash apps/android/gradlew -p apps/android :app:testDebugUnitTest :app:lintDebug :app:assembleDebug :app:assembleDebugAndroidTest --no-daemon
```

The development APK is `apps/android/app/build/outputs/apk/debug/app-debug.apk`. It is debug-signed and is **not** a release artifact. Versions are `0.1.<Git commit count>` with the same count as versionCode; the embedded source revision comes from the checkout. Local uncommitted builds are development evidence, not exact-source published packages.

Use a task-owned emulator or test device. Set an explicit serial for installs and adb commands; do not restart the shared adb server or touch other sessions’ devices. With only the intended device selected:

```sh
ANDROID_SERIAL=emulator-5554 bash apps/android/gradlew -p apps/android :app:connectedDebugAndroidTest --no-daemon
```

Instrumented tests exercise the real native shell, encrypted session roundtrip, response-body threading, and authenticated inventory → publisher → scoped logs → failed-login preservation → revocation against an explicit loopback HTTP fixture. This fixture does not operate a production Docker host. It is not a signed-APK upgrade test. Screen captures are written under the target app’s external files `evidence/`; inspect them independently—successful semantic assertions do not prove a visible, unoccluded screenshot or large-font layout.

The single repository workflow runs unit/lint/source checks and emulator tests in the Android build job before signed packaging. It retains reports and screenshots as `services-android-smoke-<SHA>` artifacts.

## Release

See [Native release operations](../../docs/NATIVE-RELEASES.md). A release requires the approved Services signing identity and all four signing environment variables. Release builds fail closed without it; there is no debug-signing fallback. Never create or replace a published signing identity to repair CI. Recovery material belongs outside this checkout and needs a separate secure backup.

Publication verifies the actual APK package, version, certificate and checksum. Android and Windows versions are selected independently from verified publication inventory. README and release-description download tables come from the same inventory; changelogs use verified installed/offered source ranges, not the release description.

## Acceptance boundaries

Unit tests, lint, debug assembly and emulator fixture tests are separate from hosted signed publication and a real signed-package install/upgrade. Do not claim installer consent, release-key continuity, native font scaling or production connectivity solely from these tests. The Go server and normal online web console remain authoritative for management and publication operations.
