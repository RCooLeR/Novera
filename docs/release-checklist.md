# Release checklist

This checklist is normative. The failing `release-gate` in
`.github/workflows/release.yml` must remain in place until every required item
is proven for the exact tag commit and the repository owner deliberately
approves publication.

Application commands run in `src/` (frontend commands in `src/frontend/`). The
root Task facade still writes artifacts to root `bin/`; workflow and governance
files remain at the repository root. See the
[repository layout](../README.md#project-layout).

## Governance and identity

- [ ] The copyright owner selected and committed the project license and
  contribution terms; package metadata and every archive agree.
- [ ] `SECURITY.md` names a monitored private route and supported-version window.
- [ ] The curated changelog identifies security fixes, migrations,
  deprecations, breaking changes, and support changes.
- [ ] The owner selected an unused `vMAJOR.MINOR.PATCH` tag for the reviewed
  commit. Check the workflow at the tag commit before authorizing publication.
  The historical local `v0.1.0` tag has an older workflow without the gate.
- [ ] The supported-target matrix in `README.md` matches actual hosted evidence.

## Exact-commit validation

- [ ] Required CI and security workflows passed for the tag commit, not merely
  for another branch commit.
- [ ] Go module verification/tidiness, tests, vet, vulnerability scan, frontend
  audit/typecheck/lint/tests, generated-binding drift, and production CSP/entry
  checks passed from a clean export.
- [ ] Race, fuzz, native WebView accessibility, real DB/provider protocol, and
  package install/launch suites required by the release scope passed.
- [ ] Performance benchmarks were collected on the documented runner and
  reviewed against the accepted allocation/latency/throughput budgets.

## Native artifacts

- [ ] On the approved Windows signing host, `task windows:sign:installer` builds
  once, signs and verifies the app, signs and verifies the generated uninstaller
  during NSIS compilation, then signs and verifies the outer installer. It
  requires SignTool, NSIS 3.08 or later, `SIGN_THUMBPRINT`, and `TIMESTAMP_SERVER`
  for the approved signing environment. The gated Windows job reads those
  two configuration variables and checks each target's executable and
  installer for the expected signer and a timestamp. It does not provision
  a certificate. Keep publication disabled until the approved signing host
  and certificate are available. Set `NOVERA_BUILD_VERSION`,
  `NOVERA_BUILD_COMMIT`, `NOVERA_BUILD_DATE` and `NOVERA_BUILD_CHANNEL` to the
  release identity in a clean checkout of the tag commit. Verify the installed
  app and uninstaller again in the test VM.
- [ ] Compare the Windows About version, PE product version, installer product
  version, Installed Apps version, and archive tag. Numeric Windows file and
  manifest versions use `MAJOR.MINOR.PATCH.0`.
- [ ] Exercise fresh install and upgrade in disposable Windows VMs for each
  architecture (AMD64 and ARM64). Include a
  running app with unsaved changes and a machine missing WebView2. Verify setup
  fails visibly if the Evergreen Runtime cannot be installed. Confirm unrelated
  files in the install folder, profile files, and workspace data survive uninstall.
- [ ] macOS app uses Developer ID, hardened runtime, notarization, stapling, and
  passes `codesign`, `spctl`, install, launch, and quit checks.
- [ ] Linux uses the selected signed distribution/package strategy and package
  dependency metadata is install-tested on each supported distribution.
- [ ] Every installer/archive is inspected for architecture, runtime version,
  executable identity, metadata, license/notices, forbidden debug settings, and
  unexpected files. Confirm the packaged icon preserves the original aspect
  ratio and displays Novera artwork on Windows, macOS and Linux.

## Supply-chain evidence

- [ ] Open **Help → About Novera → Third-party notices** offline. Check that
  `THIRD-PARTY-NOTICES.txt` and `THIRD-PARTY-INVENTORY.json` in each package
  match the renderer output. On Windows run
  `node src/frontend/scripts/check-third-party-notices.mjs bin/Novera.exe`.
  Verify the separate rights and notices for the Quarry port, Codicon font,
  installer components and WebView2 bootstrapper with the owner.
- [ ] Each shipped artifact has SHA-256 checksums, runtime and renderer
  dependency inventory in CycloneDX or SPDX, and GitHub/SLSA provenance bound
  to that artifact. Verify the SBOM entries against the built binaries and
  locked renderer dependencies.
- [ ] Checksums and evidence are independently signed or covered by a verified
  attestation; verification instructions are included in release notes.
- [ ] Action commits, builder image digests, downloaded tool checksums, and
  exact Go/Node/Task/Wails versions are recorded.
- [ ] Signing identities and release environments require protected approval;
  untrusted pull requests cannot access secrets or write permissions.
- [ ] A clean-machine smoke test downloads the candidate exactly as a user
  would, verifies it, installs/extracts it, launches it, checks About identity,
  and uninstalls it where applicable.

## Publication and rollback

- [ ] Two reviewers checked the artifact manifest and evidence; one is the
  release owner.
- [ ] Recovery/rollback instructions, credential-rotation guidance, and known
  limitations are in the release notes.
- [ ] The release is initially a draft. Publication, `make_latest`, and update
  channels happen only after final verification.
- [ ] A tested revocation/yank/advisory plan names who can respond if an
  artifact, signing identity, or workflow is compromised.
