# Services contributor / agent context

## Ownership
- `cmd/services`, `internal/`: Go server, Docker observation, durable Compose operations, authentication, publication and publisher integrations.
- `web/`: React/TypeScript online web console. Do not restore PWA/offline installation behavior.
- `apps/android/`: native Kotlin/Compose Android client.
- `apps/windows/`: native C#/WinUI Windows client, protected sessions and Velopack updates.
- `scripts/`, `.github/workflows/`: validation, versioning, selective publication and download inventory. Keep one main push workflow; the standalone publisher connectivity workflow is explicitly dispatched, not a second push build.

## Rules
- Use the existing shared checkout; inspect status before edits and preserve concurrent work. No Python project code, tests or release scripts.
- Never read/print/commit credentials or `.env`. Android signing recovery stays outside the checkout. Never replace a published signing identity to repair CI.
- Native apps are real platform controls, not WebViews or shipped HTML studies. Preserve Services' green palette, project-first Monitor, Overview/Logs detail tabs, and Current Version first in Settings above Connection. Follow Music's grouped What's new and explicit Check → Download → Install pattern; never add automatic downloads/apply or fake current-version success.
- Native clients use authenticated server sessions; do not broaden API-key access or weaken server Origin checks to support clients. Keep update transport separate from server cookies/passwords. Login failure must preserve the previous connection; 401 revocation must stop old reads/actions.
- Logs are scoped, bounded and cursor-based. Preserve opaque server ordering, partial-source warnings, explicit rotation/reset errors and cancellation on navigation; never turn unavailable logs into empty success.
- Runtime container health, publisher reconciliation and actual publication delivery are distinct. Advanced publisher mutation remains in the web console unless explicitly implemented with its full approval, identity, revocation and retry boundaries.
- Docker image changes remain explicitly reviewed and opt-in. Timeout after a mutation is uncertain acceptance, not rollback; inspect Activity before retrying. Do not test against production Docker/accounts.
- Build/publish each platform only when inputs changed since its verified publication; unchanged outputs retain their original source/version/URL. Use one normal Services release with version-specific downloads and checksums; generate README and release download tables from the same verified inventory. Do not overwrite existing binaries or substitute GitHub release descriptions for native changelog data.
- Distinguish tests, cross-compilation, native launch/install/upgrade and verified hosted publication. A PE built on Linux or a mocked APK updater is not runtime acceptance.

## Validation
From the root: `go test ./...`, `go vet ./...`, `node --test scripts/*.test.mjs`.
Web: `npm --prefix web test`, `npm --prefix web run lint`, `npm --prefix web run build`; use `web/tests/` browser suites with a discovered Playwright module/Chromium.
Native commands and packaging contracts: component READMEs and `docs/NATIVE-RELEASES.md`. Keep native tests, packaging and installed-app smoke checks in each platform's build job. Never weaken a native runtime gate to make cross-compilation look like successful installation.

Do not commit/push without task authorization. After an authorized push, verify the remote SHA, monitor all matching Actions runs to completion, and verify exact-source release manifests and downloaded asset bytes before reporting usable versions.
