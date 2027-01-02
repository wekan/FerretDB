# Release menus and automated dependency checks

Run `./build.sh` or `build.bat` and select **Release All** or
**Release All Missing**. WeKan lists them under Releases / Release.
The commands are also available as `build.sh release-all` and
`build.sh release-all-missing` (or `build.bat` on Windows).
Windows uses Git Bash; Python 3, Git and authenticated GitHub CLI must be on PATH.

Menu 13 and the full release workflow calculate the next v1 tag from
CHANGELOG.md. For example, v1.99.4 becomes v1.100.0, followed by v1.101.0.
An explicit version must match. Preview the tag without network access with
`python3 releases/remote-release.py --changelog-version`.

Menu 13 dispatches the committed source. When Upcoming is still present,
Actions records the release heading on main-v1 and tags that same commit.
Pull the new commit before preparing the following release. A release
already prepared by Release All keeps its version when Actions runs.

Release All requires a nonempty Upcoming section, runs automated checks,
prepares the next release heading/version, commits all nonignored changes
including new files, pushes the default branch, and dispatches Actions.
Builds and publication run in Actions. Release All Missing keeps the existing
version and notes, commits pending changes, and retries failed or missing outputs.
It selects the latest published release or accepts an explicit release version.
No new Upcoming section is needed merely to complete an existing release.

Use `./build.sh release-all --check` or `./build.sh release-all-missing --check`
for a preflight without commits, pushes or dispatch. Version resolution can
contact GitHub. `python3 releases/remote-release.py --audit` runs local checks.

Dependency checks are **best effort**, not a requirement for AI approval or an
exhaustive manual review. Ordinary changed hashes and missing historical review
records are informational. Builds stop on detected indicators:

- A file or artifact matches a known telemetry/security hash.
- Source introduces suspicious keyword occurrences beyond its existing baseline.
- Source contains a new HTTP(S) URL literal outside its URL allowlist.
- Existing artifact signature checks find known telemetry implementations.

The checks report affected paths and indicator types. URL query strings and
credentials are not printed. Normal local logging and baseline-compatible code
remain allowed. Standard npm and Go registry URLs are dependency transport and
are excluded from the new-URL rule. Patch inputs inspect added lines, so removing
telemetry does not itself trigger a warning about the deleted reporting code.

`risk-baseline.json` holds comparison data; `dependency-review.json` is retained
as an informational metadata fingerprint list. A missing initial URL baseline
warns instead of blocking everything; known hashes and keyword checks still run.
Binary URL comparisons are supported when `artifactUrls` is configured; other
binary checks use known hashes and telemetry signatures. These heuristics can
have false positives and cannot prove the absence of arbitrary reporting code.

Fix unwanted reporting when detected. Legitimate URLs/keywords can be configured
in the baseline without AI approval. `allowUrlPatternsByFile` optionally permits
full-match URL patterns in named files only; keep hosts and paths specific.
The website uses this for Node 26 version-directory links on its install page. To explicitly record expected source data:
`python3 releases/risk-audit.py --source . --record-baseline`.
Do not baseline unwanted reporting. Patch repositories use a separate
`upstream-risk-baseline.json` for their upstream source; pass it with `--policy`.
Release commands never silently update these baselines to hide findings.

Run `python3 -B tests/remoteRelease.test.py` and
`python3 -B tests/riskAudit.test.py` for offline positive and negative tests.
Release writes are mocked. Dispatch uses an explicit repository and branch,
following the [GitHub CLI interface](https://cli.github.com/manual/gh_workflow_run).
A failed commit or push prevents dispatch. If dispatch fails after pushing,
retry that prepared version rather than incrementing again.

FerretDB releases use main-v1 and increment the v1 minor without rolling into v2.
Actions creates the prepared tag; missing builds stamp the requested version.
Complete binary/checksum pairs are skipped; incomplete pairs are replaced
together. The missing workflow also dispatches absent Docker publication or
retries a failed matching Docker workflow, preserving a successful matching run.

FerretDB records exact known dependency keyword lines, with an explanation, in
`dependency-review.json` under `knownKeywordMatches`. These are informational
false positives for default outbound reporting, not a claim that optional
tracing code is absent. A new module, version, checksum or file location is not
covered by an existing line entry and still produces a warning. These entries
never suppress the independent source or binary risk checks. Go tool telemetry
configuration is separate; a metadata allowance does not disable any tool.

## Signing macOS releases

Linux stages audited Mac executables separately. A macOS job signs each
one with Developer ID and submits a temporary ZIP to Apple. Only accepted
executables and their final SHA-256 files go on the release. The other
platforms still upload directly from the build.

Release All and Release All Missing use the following Actions secrets
on this repository or shared by the organization. Set
`APPLE_CERTIFICATE_BASE64` to the base64-encoded Developer ID Application
PKCS#12 export including its private key, `APPLE_CERTIFICATE_PASSWORD` to
the export password, `APPLE_TEAM_ID` to the signing team, `APPLE_ID` to
the Apple account and `APPLE_APP_SPECIFIC_PASSWORD` to its app-specific
password. Release All Missing skips existing complete download pairs.
