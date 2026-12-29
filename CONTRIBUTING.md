# Contributing

Thanks for helping. Bug reports, fixes and documentation improvements are
welcome. For a larger change, open an issue first so we can agree on the
approach. Security problems go through [SECURITY.md](SECURITY.md), not
public issues.

## Build

You need Go (the version in `go.mod`; the `toolchain` line makes `go`
download it) and a C toolchain, because password checks use PAM through cgo:

- macOS: the Xcode command line tools (`xcode-select --install`).
- Linux: gcc and the PAM headers (`sudo apt install build-essential libpam0g-dev`
  on Debian and Ubuntu, `sudo dnf install gcc pam-devel` on Fedora).
- Windows: only Go. Everything is built without cgo there (below).

```sh
make build     # bin/cravv-connect, bin/cravv-relay, bin/cravv-conformance
```

On Windows, in PowerShell (keep the programs in one folder, because
`cravv-connect-background.exe` starts the `cravv-connect.exe` beside it at
sign-in):

```powershell
$env:CGO_ENABLED = '0'
go build -o bin\ ./cmd/cravv-connect ./cmd/cravv-relay
go build -ldflags "-H=windowsgui" -o bin\ ./cmd/cravv-connect-background
```

From macOS or Linux, put `GOOS=windows GOARCH=amd64 CGO_ENABLED=0` (or `arm64`)
in front of `go build` or `go vet`.

For the Cloudflare relay you need Node.js 22 or newer:

```sh
make relay-cf-test    # typecheck and the Vitest suite, no Cloudflare account needed
make conformance-cf   # the Go conformance suite against relay-cf under wrangler dev
```

## Test

```sh
gofmt -l .     # must print nothing
make vet
make test      # go test ./... -race -count=1
```

On Windows run `go test ./... -count=1 -timeout 20m` with `CGO_ENABLED=0`; the
race detector needs cgo. Tests that make symlinks need Developer Mode or an
administrator terminal; without that they fail or are skipped. CI runs the tests on
Windows too, and only vets and builds the arm64 version.

The tests never touch your real `~/.claude`, `~/.cravv-connect`, Keychain or
login services, nor your Windows registry `Run` key, `PATH`, Windows Hello or
notifications: they use temporary homes, temporary registry keys and fakes.
Please keep it that way in new tests.

What no automated test can see on Windows (Windows Hello, notifications,
sign-in) is checked by hand before a release, with
[docs/windows-checklist.md](docs/windows-checklist.md).

Some tests check the documentation against the code, and they fail a change
that forgets the docs:

- `TestREADMEDocumentsEveryCommand`: every CLI command and flag is in the
  README's CLI reference.
- `TestIPCDocMatchesRegistry`: every daemon IPC method is in
  `protocol/ipc-v1.md`, with the right gate.
- `TestDocsHaveNoEmDashes` and the UI copy tests: no em dashes in Markdown or
  user-facing text. Use a colon, a semicolon, parentheses or two sentences.
- `TestReadmeWindowsInstall` and `TestSecurityDocCoversWindows`: the Windows
  sections of the README and `docs/security.md`.
- `TestThirdPartyLicensesUpToDate`: after changing `go.mod`, regenerate
  `THIRD_PARTY_LICENSES` with `scripts/third_party_licenses.sh > THIRD_PARTY_LICENSES`.

A change to a wire format also updates its spec in `protocol/`, and a relay
change keeps both relays passing the conformance suite.

## Pull requests

- Keep a pull request to one change, with tests that fail without it.
- Match the surrounding code: small interfaces, the existing naming, comments
  that say why.
- Anything that widens what a peer, a relay or an agent can do needs a note
  in [docs/security.md](docs/security.md).
- Add a line to the "Unreleased" section of [CHANGELOG.md](CHANGELOG.md).

By contributing you agree that your contribution is licensed under the MIT
license in [LICENSE](LICENSE).
