# T-094: Fix what the first dependency scan found

| Field | Value |
| --- | --- |
| Type | task |
| Status | done |
| Priority | P2 |
| Sprint | none (found by T-093, S24) |
| Parent | none |
| Estimate | S |
| Links | `go.mod`, `Makefile` (`GOTOOLCHAIN`), `web/package-lock.json`, `package-lock.json` |

## Goal

Fix the findings below, which the T-093 scans report as warnings that do not block CI. With none left, a new finding stands out.

## Found on 2026-12-24

- **Go:** `govulncheck` finds 28 vulnerabilities that the code can reach. All are in the standard library of Go 1.26.2, and the ones read name a fix in 1.26.3 to 1.26.6.
- **`web`:** 1 high (`source-map-js`) and 1 moderate (`baseline-browser-mapping`).
- **Root package** (Markdown linter only): 3 high, 1 moderate, 3 low.

## Done when

- [x] Go is on a patch release with every fix, in each place that names the version.
- [x] `npm audit` is clean in both packages, and the web checks pass.
- [x] It is decided whether a finding should now block a pull request.

## Notes

- `npm audit` says that `npm audit fix` covers every npm finding.

## Resolution

Done on `feat/s24-pr03`.

- **Go 1.26.12:** `govulncheck` finds 0 vulnerabilities that the code can reach. Both Dockerfiles now pin that release, because they build with `GOTOOLCHAIN=local` and an older cached image would refuse `go.mod`.
- **npm:** `npm audit` finds 0 in both packages. `web` had grown from 2 to 21 since the first scan; the root still had 7.
- **`katex` override in `package.json`:** `markdownlint` depends on an old `katex` with no fixed release in its range. Remove the override when `micromark-extension-math` accepts `katex` 0.19.
- **Blocking:** the owner decided on 2026-12-25 that a finding stays a warning and does not block a pull request. The scan already works that way, so `.github/` did not change.
