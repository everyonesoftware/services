# Native release operations

Services uses one `verify-and-publish.yml` workflow, with validation, one Android job, one Windows job, the existing server publication/notification chain, and a final native release/download refresh job. The explicit `services-connection-test` workflow remains separate and manual.

## Selection and versions

`node scripts/native-selection.mjs` reads GitHub through `gh`, scans paginated stable releases, downloads and hashes the actual assets, verifies manifests and the fully resolved tag source, then compares each platform's last verified published source to the checkout using real Git ancestry and NUL-delimited diffs. No release means that platform needs its first build. Missing history, divergent sources, malformed metadata, transport failures and invalid asset bytes fail closed. A newer published revision suppresses stale runs. Documentation and the exact `scripts/current-downloads.mjs` / `scripts/current-downloads.test.mjs` paths alone do not rebuild apps; unknown inputs conservatively affect every component. Shared workflow and native release/selection tooling changes affect every component rather than relying on source-section heuristics that could falsely skip a build. Native directories affect only their platform; Go/web/container and publisher integration inputs affect the server. Selection never advances a publication baseline.

Server baselines use paginated completed main push/dispatch runs and the successful `Server` job, not the workflow conclusion: failed notification retries must not cause a duplicate container push. All existing immutable notification capture, persisted retry payload, root digest, federated tailnet authentication and sender retry/security behavior remain unchanged.

Dispatch `component` limits selection to `all`, `android`, `windows`, `server`, or `maintenance`. Explicit `android` and `windows` targets evaluate only that platform, even before either platform has published; there is no first-release exception that selects the other platform. It does not force unchanged builds or downgrades. Maintenance refreshes the existing download inventory without a rebuild. Pushes and PRs select automatically. Each selected platform publishes independently of whether the server or another native platform succeeded; unchanged or failed native outputs retain their previous release and version. The final native job restores only successful build inventories and refreshes download tables even on docs-only runs.

Native version is `0.1.<git rev-list --count HEAD>` and the stable shared tag is `v0.1.<count>`. Source is the exact 40-hex SHA. Complete history and count 1..65534 are required. Server `APP_VERSION` remains the existing integer commit count.

## Android

JDK 21, SDK 36/build tools 36.0.0, repository Gradle wrapper:

```sh
bash apps/android/gradlew -p apps/android :app:testDebugUnitTest :app:lintDebug :app:assembleDebug -PservicesCommitCount=N --no-daemon
bash apps/android/gradlew -p apps/android :app:assembleRelease -PservicesCommitCount=N --no-daemon
node scripts/native-release.mjs android-package --apk apps/android/app/build/outputs/apk/release/app-release.apk --directory dist/android
```

Provisioning a signing key requires owner approval. CI requires `SERVICES_KEYSTORE_BASE64`, `SERVICES_KEYSTORE_PASSWORD`, `SERVICES_KEY_ALIAS`, and `SERVICES_KEY_PASSWORD` repository secrets. It decodes the keystore into a private runner-temp file, exports `SERVICES_KEYSTORE_PATH` for Gradle, and deletes the file on exit. No signing secrets are exposed to PR builds. No missing-key fallback is allowed. `apksigner verify --print-certs` supplies the certificate digest and `apkanalyzer manifest` verifies the actual package ID, version name and version code before creating release metadata.

Assets: `services-android-0.1.N.apk`, its `.sha256`, and `services-android-release.json`. The manifest binds schema 1, android, package `com.everyonesoftware.services`, exact source/tag/version/code, APK filename/hash and certificate SHA-256.

## Windows

CI requires these Windows-worker interfaces:

```powershell
dotnet test apps/windows/Services.Core.Tests/Services.Core.Tests.csproj -c Release
./apps/windows/scripts/build-windows-installer.ps1 -Version 0.1.N -SourceCommit <exact-40-hex-SHA> -OutputDirectory dist/windows-build -AllowUnsigned
node scripts/native-release.mjs validate --platform windows --directory dist/windows-build/releases
./apps/windows/scripts/test-windows-installer.ps1 -InstallerPath dist/windows-build/releases/ServicesWindows-win-x64-Setup.exe -EvidenceDirectory dist/windows-smoke
```

The build script must produce the real self-contained WinUI application and Velopack package, not substitute executables. The smoke script must install, launch the real native app, capture a screenshot/evidence and uninstall, failing the job on any failed gate. The pinned SDK comes from `apps/windows/global.json`. The packaging script owns the exact publish/Velopack invocations and PRI/XAML correctness.

Required inventory: `ServicesWindows-win-x64-Setup.exe`, its `.sha256`, `ServicesWindows-0.1.N-win-x64-full.nupkg`, `releases.win-x64.json`, `services-windows-release.json`, plus actual Velopack-generated `RELEASES-win-x64` when produced. The manifest binds schema 1, windows, package `ServicesWindows`, version/source/tag, and `installer`, `package`, `feed` objects containing exact `file` and SHA-256. The JSON feed must name that version's full package. Additional generated files are retained and byte-read back, never silently synthesized. Windows distribution is presently unsigned and the downloads table says so.

## Publication and downloads

```sh
node scripts/native-release.mjs version
node scripts/native-release.mjs validate --platform android --directory dist/android
# Omit an unchanged platform argument. No arguments means no native release write.
node scripts/native-release.mjs publish --android dist/android --windows dist/windows
node scripts/current-downloads.mjs --output-directory /path/to/preview
node scripts/current-downloads.mjs --publish
```

GitHub operations require `GITHUB_REPOSITORY=everyonesoftware/services` and `GH_TOKEN`; scripts use `gh api` with argument arrays, no shell or Python. The final job has contents-write permission; builders and PR validation do not. The whole workflow's repository publication concurrency lock serializes pushes, notification lifecycles, native publication, release descriptions and README writes. Never run an independent automated publisher outside that lock.

Publication validates every local inventory before writes, refuses mismatched source/tag identities, creates a draft when necessary, preflights every colliding asset, never uploads with clobber, uploads missing files, and downloads the exact asset bytes for equality before marking the release stable. An identical retry retains the existing assets. Conflicting bytes fail rather than overwrite. New-release uploads remain draft on failure. An already public same-tag release can expose newly appended platform files before the final readback; no claim of atomic multi-asset GitHub publication is made.

Current-download discovery verifies actual bytes and provenance, not asset names alone. Android and Windows rows select independent latest verified versions. No release boilerplate or fabricated web binary is added: the existing dashboard is distributed in the GHCR server image. README and release descriptions share one managed Current downloads table; all prose outside its unique ordered `<!-- current-downloads:start -->` / `<!-- current-downloads:end -->` block is preserved. An empty release body can be bootstrapped; a nonempty body without valid markers fails closed. README missing or duplicate markers fail. README writes use the original blob SHA for real API compare-and-swap and read back the exact text. Release PATCH has no documented CAS; a fresh GET detects observable changes and the shared publication lock serializes automated writers. Humans must not edit release descriptions during publication. Every remote write is read back.

## Local verification

```sh
node --test scripts/native-*.test.mjs scripts/current-downloads*.test.mjs
node --test scripts/*.test.mjs
go test ./internal/githubapp
```

Tests use real temporary Git repositories for ancestry/diff decisions and injected `gh` boundaries for publication/download policies. Local boundary tests do not establish hosted signing, Velopack installation, desktop launch, screenshot or uninstall acceptance: those require the actual Windows and signed Android CI gates. This tooling itself never creates keys, commits, pushes or modifies remotes unless explicitly run in publication mode.
