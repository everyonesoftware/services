# Services for Windows

A native C#/WinUI desktop client for a Services server, not a WebView or an offline copy of the web console. The application targets Windows 10 build 19041 or later, x64, with .NET 10 and Windows App SDK. Release packaging is self-contained; users do not need to install the development SDK.

## Experience and architecture

- **Monitor** is project-first, with search, update/attention filters and container inspection. A dedicated project detail view has **Overview** and **Logs** tabs. Image checks and reviewed project updates call the server; no Docker daemon runs in the client.
- **Activity** shows server operations. Windows asks the server to verify running images against the registry before showing a project update for confirmation. Approval submits only the listed services, references and immutable digests, after rechecking Activity and monitoring health. An older server or failed verification cannot submit an update. Different images are not necessarily newer, and this action does not offer rollback. After a lost response, inspect Activity before starting another review; Windows does not retry the submission automatically.
- **Publishers** reports integration/reconciliation/publication state separately from container runtime health. Advanced publisher management opens the web console; the native client does not silently implement publisher mutations.
- **Settings** puts **Current Version** and application updates above **Connection**. Services uses its green/cream palette and the existing pulse artwork from `web/public/monitor.svg`.

| Path | Responsibility |
| --- | --- |
| `Services.Core/` | Platform-neutral session coordinator, authenticated HTTP protocol/models, project/publisher policies, bounded log buffer, explicit update state machine and exact-source changelog client. |
| `Services.Core.Tests/` | xUnit protocol, state, policy, changelog and updater tests; feed tests link the real Windows feed implementation. |
| `Services.App/` | Native WinUI controls, Windows credential-vault persistence, Velopack backend and updater panel. `Program.cs` handles Velopack lifecycle before starting WinUI; `Shell.xaml` is an embedded resource loaded through `XamlReader`, with handlers attached in C#. The application supplies the real WinUI metadata provider and initializes control resources during launch. |
| `validation/` | Source-wiring contracts, decoded-icon/determinism tests and an isolated real-Go-server protocol runner. |
| `scripts/` | Icon generation, Windows-only native publish/Velopack packaging and fail-closed installed-app smoke acceptance. |

Native Windows publish retains merged `resources.pri`; parsing embedded XAML or cross-compiling C# does not establish that native controls, templates and resources load successfully.

## Connection and session boundaries

Connect with the server origin and a Services username/password. Origins must be HTTPS without a path, user info, query or fragment; HTTP is allowed only for loopback development. Requests use the server-issued `services_session` cookie and matching `Origin` header, not an API key. Redirects are disabled on the Services transport.

Only the opaque session token goes into Windows `PasswordVault`. The origin, username and credential identifier are atomically replaced in `%LOCALAPPDATA%\EveryoneSoftware\Services\connection.json`; the password is not persisted. Restoration verifies `/api/auth/me` before showing server data. A failed replacement login preserves the previous connection. Session-generation fencing/cancellation prevents old asynchronous results from becoming current; a 401 revokes the active client, clears saved session state and stops further authenticated requests. Sign-out clears local state even if server logout cannot be reached.

Server reads normally have a 20-second deadline; image checks allow 123 seconds. Response bodies are capped at 24 MiB before deserialization. These are client safety bounds, not guarantees of server availability. Observations refresh every 15 seconds while connected; unavailable monitoring is marked stale and disables project mutations rather than inventing healthy data.

## Logs

Logs are explicitly scoped by project and optionally container. Requests ask for 200 entries, use opaque server cursors for older history and `after` for follow, and never send both together. IDs deduplicate entries without re-sorting server order. Log pages reject invalid streams/IDs and a computed `LogEntry.Size` sum over `8 * 1024 * 1024`; the viewer keeps at most 10,000 entries under the same size budget and reports trimming. `Size` sums string lengths (ID, timestamp, container ID/name and message), not encoded bytes; this is neither an 8 MiB wire-size limit nor a total-process-memory limit. The separate 24 MiB HTTP response cap still applies.

The detail view uses its remaining-height native scroll viewport. Older pages can be requested explicitly or near the top; follow polls again after 1.5 seconds when no newer page is available. Browsing upward pauses follow. Navigation, scope changes, sign-out and window closure cancel old work. Partial-source warnings remain visible. Invalid/rotated continuation (400/409) requires an explicit reset; unavailable logs do not become an empty successful history.

## Application updates and What's new

The Music-style flow is **Check for updates → Download update → Restart and install**, each an explicit action. Startup does not check/download/apply automatically, and Velopack auto-apply on startup is disabled. Checking failures are errors, not “up to date.” Loose development builds explain that an installed Velopack application is required. Session preservation must succeed before restart/apply.

The unauthenticated update transport is separate from Services cookies and passwords. The backend uses the `ServicesWindows` identity and `win-x64` channel, rejects downgrades and wrong package identities, disables deltas and pages GitHub release discovery with a hard limit. It selects the highest matching Windows full-package feed, rather than assuming GitHub's latest release belongs to Windows. Stable `v0.1.N` releases are preferred over same-version legacy `windows-v0.1.N` releases. Truncated/ambiguous inventories fail rather than report a successful check.

**What's new** is loaded lazily for the offered version. `ChangelogClient` validates that version's Windows release manifest and compares the installed assembly's exact source SHA to the offered source SHA. It collects the complete compare range (at most 100 pages / 10,000 commits, under a 45-second deadline); missing identities or incomplete history are unavailable, not fabricated notes. GitHub release descriptions are not changelog input.

Summaries group fixes and improvements, strip conventional prefixes and retain original commits in nested details. Documentation/CI subjects and explicit `android`/`web` scopes (including breaking-change prefixes) are omitted from the summary. Ambiguous/shared `build` and `chore` changes, Windows-scoped changes and unknown scopes remain visible. Omitted summary entries still exist in original commit details. Failed notes can be retried and do not block a package download.

## Development checks

Run from the repository root unless shown otherwise. Use the SDK pinned by `apps/windows/global.json` (10.0.404, latest patch roll-forward); the app pins WinUI 1.8.260803003 and Velopack 1.2.161. Node is required for contracts and icon generation; Go is also required for the isolated protocol runner.

```sh
# All portable core tests (no Windows desktop needed).
dotnet test apps/windows/Services.Core.Tests/Services.Core.Tests.csproj -c Release

# Focused changelog regression tests.
dotnet test apps/windows/Services.Core.Tests/Services.Core.Tests.csproj -c Release --filter FullyQualifiedName~ChangelogTests

# Source-wiring, decoded branding and installer shortcut policy (requires pwsh).
node --test apps/windows/validation/*.test.mjs

# Real local Go dashboard + C# client; isolated fixture, not production Docker/accounts.
node apps/windows/validation/server-integration.mjs

# Deliberately regenerate checked-in ICO/PNG from the approved source artwork.
node apps/windows/scripts/generate-icons.mjs
```

The branding test decodes all seven PNG images inside the ICO (16/24/32/48/64/128/256), checks PNG CRCs, decompression and RGBA scanlines, representative background/transparency/pulse pixels, and the standalone 256px PNG. It also rejects corrupted/truncated images and runs the actual generator twice in an isolated scratch tree, comparing exact output bytes without rewriting checkout assets. The shortcut policy test exercises the smoke script's PowerShell checks without running Setup or modifying real Start menu links. Packaging runs both as part of its Node gate.

## Native build, installer and acceptance

Use native Windows with the pinned .NET SDK, Windows SDK/WinUI build tools, Node, Git and PowerShell 7.2+. Full Git history is required. This command builds a distributable package, unlike Linux compile-only overrides. Run from the repository root and use a new/empty output directory:

```powershell
$source = (git rev-parse HEAD).Trim()
$version = "0.1.$((git rev-list --count HEAD).Trim())"
./apps/windows/scripts/build-windows-installer.ps1 -Version $version -SourceCommit $source -OutputDirectory dist/windows-build -AllowUnsigned
node scripts/native-release.mjs validate --platform windows --directory dist/windows-build/releases

# Disposable, unlocked interactive Windows account only; no prior Services profile/install.
./apps/windows/scripts/test-windows-installer.ps1 -InstallerPath dist/windows-build/releases/ServicesWindows-win-x64-Setup.exe -EvidenceDirectory dist/windows-smoke
```

`build-installer.ps1` is a compatibility entry point; `build-windows-installer.ps1` owns packaging. Packaging verifies exact HEAD/source and `0.1.<commit-count>` (count 1..65534), runs core and source contracts, publishes the real self-contained `Services.exe`, requires native runtime/PRI payloads and matching assembly source metadata, restores the pinned `vpk` tool, and packs `ServicesWindows` with the Services ICO. The ICO is also embedded in the executable and copied for the running window's `AppWindow.SetIcon`.

Setup creates one per-user Start menu link at `Programs\EveryoneSoftware\Services.lnk`, not a generic desktop or Start menu root link. Smoke preflight refuses any occupied launcher slot or existing app/legacy shortcut. Only the `Services.lnk` in Windows' Administrative Tools known folders targeting the actual system `services.msc` snap-in is exempted. The smoke records the link path, target, arguments and SHA-256 in `preflight-shortcuts.json`, checks that the system shortcut remains byte-identical, and independently verifies that the new link targets the isolated `current\Services.exe` and is gone after supported uninstall.

Output in `dist/windows-build/releases/` includes:

- `ServicesWindows-win-x64-Setup.exe` and its `.sha256`;
- `ServicesWindows-0.1.N-win-x64-full.nupkg`;
- `releases.win-x64.json` and the actual Velopack `RELEASES-win-x64`;
- `services-windows-release.json`, binding platform/package/version/source/tag and installer/package/feed SHA-256 values.

Distribution is currently **unsigned**; `-AllowUnsigned` is mandatory, not a signing bypass presented as a signed build. Release publication and current-download refresh are owned by the repository's shared workflow/tooling, not this app's updater. See `../../docs/NATIVE-RELEASES.md` for selection, immutable inventory and publication/readback rules.

### What validation establishes

- **Core tests:** executable protocol/policy/state behavior, including failure/cancellation and mocked update boundaries. They do not install an app or exercise the real Windows credential vault.
- **Node contracts:** source wiring and image integrity/determinism. They do not prove native taskbar appearance, high-DPI rendering, title-bar dragging or focus behavior.
- **Local server runner:** real Go dashboard auth/cookie restoration, projects/monitor/Activity, publisher availability, registry review and exact target readback from the durable operation journal, logs and logout revocation against a controlled fixture. It verifies queuing, not worker execution, production Docker or publisher delivery.
- **Cross-compilation:** checks real C#/WinRT package references and emits Windows code. It is not proof of self-contained native packaging, merged PRI resolution, installation or launch.
- **Windows workflow:** requires native publish/inventory validation followed by the installed-app smoke script. That script verifies installation/registry/shortcuts/payload, launches the installed `Services.exe`, requires a responsive visible window on an unlocked interactive desktop, captures nonblank screenshot evidence, closes normally and verifies uninstall removal. A headless/locked worker fails; process existence alone is insufficient. Retained evidence, not the presence of a workflow step, establishes a particular run's result.

The smoke gate does **not** by itself prove authenticated UI workflows, vault restore across a real update, an installed-version upgrade/restart, live log scrolling, taskbar/pinned-shortcut rendering, accessibility or all DPI/window states. Those need separate native interactive evidence. No passing local source test is a claim that those runtime checks or hosted publication have occurred.
