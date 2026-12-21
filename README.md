# Alma (Go)

Alma links dotfile modules from a repository into selected destinations.
This migration reads **YAML only**: `repository.yml` and per-module `.alma.yml`.
It never imports legacy JSON or legacy link history. The implemented behavior
and approved differences are specified in [MIGRATION.md](MIGRATION.md); progress
and remaining rollout gates are in [PLAN.md](PLAN.md).

## Build and safe rehearsal

Go 1.23+ is required. `gopkg.in/yaml.v3` is pinned in `go.mod`/`go.sum`;
a clean build needs it cached or a reachable Go module proxy.

```sh
go build -o alma ./cmd/alma
go test ./... -count=1
sh scripts/rehearse.sh
```

The POSIX rehearsal builds a temporary CLI, copies only sanitized
[`repository.yml`](internal/e2e/testdata/repository.yml) and
[`.alma.yml`](internal/e2e/testdata/mod/.alma.yml) fixtures, adds quoted home-only and spaced YAML paths, previews and links **inside a disposable sandbox**,
checks history and repeat conflicts, then removes the sandbox. It does not run `install`/`configure` or use real dotfiles.
Windows behavior is covered by the fixture subprocess tests and native CI.

## Configuration and module layout

A repository contains **one-level modules**: each module is a direct child
directory with a single-component name (including hidden directory names).
The repository root is not a module; directories inside a module are payload,
not nested modules. Neither config file is eligible to become link payload,
even if explicitly mapped. A module without `.alma.yml` is valid and links
its discovered files only when there is a default destination. A configured module whose
platform sections do not match is unavailable for linking or commands.

`<config-base>/alma/repository.yml` (paths below are relative to an effective
working directory such as the rehearsal's `work/`):

```yaml
repositories:
  - name: fixtures
    repositoryPath: "../repository"
    linkPath: "../target"
```

`<repository>/mod/.alma.yml` (the [tested example](internal/e2e/testdata/mod/.alma.yml)):

```yaml
platforms:
  - platform: default
    links:
      - source: editor/config
        target: renamed/config
      - source: folder
        target: mapped-folder
    exclude:
      - scratch
    excludeReadme: true
```

`editor/config` selects that exact module-relative file, not any other
`config`; `folder` creates **one directory symlink**, not child links.
When there is a default destination, unmapped files are also linked
recursively, preserving relative paths. Without one, unmapped files are skipped.
`exclude: [scratch]` removes that source subtree; excluding a child *inside*
an explicitly linked directory cannot hide it—exclude the directory itself.
Configured modules exclude root `README.md`, `README.txt`, and `README` by
default; explicitly set `excludeReadme: false` to include them. Unconfigured
modules do not auto-exclude README files. Source symlinks are skipped.

Matching platform sections merge from least to most specific (`default`, then
OS/distribution/architecture selectors); later equal-specificity sections win
for scalars and mappings, while exclusions append. Optional fields include
`target`, `install`, and `configure`. Paths in YAML use `/`, never `\`.
`install` is either a trusted **shell string** or an **app mapping** that
installs GitHub release binaries natively (see below); mixing the two forms
across the matching platform sections of one module is a configuration error.
`target: "~"` means the home directory; bare `target: ~` is YAML null and is
rejected. `%DOCUMENTS%` expands to Documents; `%APPDATA%` expands only on
Windows, to roaming application data. Unknown fields, malformed types, and
explicit YAML nulls are errors. `.yaml` filename aliases are not supported.

## Commands and effects

```text
alma help
alma --version                # build version; no configuration needed
alma ls                       # configured repository names
alma ls fixtures              # direct-child modules, including unavailable ones
alma info                     # paths, platform, repository availability
alma info fixtures            # module summaries
alma info fixtures mod        # resolved module settings/destinations
alma readme fixtures mod      # first README.md, README.txt, README; literal text
alma link fixtures mod -d     # same as --dry-run; no filesystem writes
alma link fixtures mod        # real symlinks and Go history
alma link fixtures mod -f     # same as --force; replaces existing file and link destinations
alma link fixtures mod --force-dirs  # also replaces directories, deleting their contents
alma install fixtures mod     # ONLY when its trusted YAML command is intended
alma configure fixtures mod   # ONLY when its trusted YAML command is intended
alma update --all             # update every tracked app install for this platform
alma update --all --dry-run   # show version drift without installing
alma update fixtures mod      # update one tracked module's app install
alma diag list                # diagnostic helper names
```

For `alma link mod`, the working directory supplies the source repository,
not a destination. An explicit module `target:` supplies the default for
unmapped files and the base for relative mappings. Without a module target,
only explicit mappings are used, and their destinations must resolve to
absolute paths (for example, `~/.config/editor/config`). A local module
`target:` must likewise resolve to an absolute path. If no links are planned,
the local invocation succeeds without writing anything. Named repositories
retain their default: the configured `linkPath`, or the parent of the
working directory if that setting is omitted. Unknown names and invalid
module names fail rather than falling back. Commands and names are case-sensitive.
`readme` reads without running a script, even when a configured module is
unavailable. `install` and `configure` run only on explicit request: inspect
and trust the YAML first. They accept **single-line** commands, run
non-interactively with `sh -c` on Linux or `pwsh -c` on Windows in the
effective working directory, and propagate failure; other OSes do not have
shell execution support. `unlink` is unsupported and deletes nothing.

### GitHub release app installs

`install:` may be a mapping instead of a shell command:

```yaml
platforms:
  - platform: default
    install:
      repo: jesseduffield/lazygit   # required: owner/name
      dir: ~/.local/bin             # default: ~/.local/bin
      binaries: [lazygit]           # archive members to install
      strip: 1                      # leading path components to drop
      prerelease: false             # opt in to pre-release selection (see below)
  - platform: linux-x64
    install:
      asset: "lazygit_*_linux_x86_64.tar.gz"  # glob over release asset names
  - platform: linux-alpine
    install:
      asset: "lazygit_*_linux-musl-x86_64.tar.gz"
      version: v0.44.1              # pin a release tag (default: latest)
```

Fields merge across matching platform sections from least to most specific,
so shared fields (`repo`, `dir`, `binaries`, `strip`) live under `default`
while selectors override `asset` or `version`. `alma install fixtures mod`
resolves the release, downloads the selected asset, verifies its SHA-256
against the release's `checksums.txt` or `<asset>.sha256` when present (a
missing or mismatched checksum fails the install; a release without any
checksum asset installs with a warning), extracts the requested binaries
from `.tar.gz`, `.tgz`, `.tar`, or `.zip` archives, and replaces each
destination atomically with mode `0755`. A non-archive asset is installed as
a single binary named after the repository. Supported archive formats are
limited to those extensions; `.zst`, `.xz`, and similar are rejected.

Each successful install is recorded under
`<app-data>/alma/apps-v1/`. `alma update` refreshes only recorded installs
whose platform matches the current one; `--all` visits every record,
otherwise the command takes a repository and module. Version comparisons,
`--dry-run` output, and updates use the same resolution as install, so a
dry run is read-only. Set `GITHUB_TOKEN` to raise GitHub API rate limits, and
`ALMA_GITHUB_API` to point the resolver at another API base (tests only).
Raw shell `install:` commands are not tracked, so `update` never touches
them.

GitHub's `latest` endpoint hides pre-releases. `prerelease: true` opts a
mapping into the releases listing instead, so `alma install`/`update`
follow the newest release of any kind — useful for projects (including
alma itself) whose builds are published as pre-releases. A pinned
`version:` always uses the tag endpoint and is unaffected. Releases
published by alma2's own workflow ship a `checksums.txt`, so alma
self-installs are SHA-256 verified; on Windows an in-place self-update
renames the running binary aside before replacing it.

```yaml
# alma can update itself:
install:
  repo: ADIX7/alma2
  asset: alma-linux-amd64
  binaries: [alma]        # install as alma, not alma2
  prerelease: true        # alma2 builds are pre-releases
```

The **Draft release** workflow always attaches `checksums.txt`. Running
it with the `publish_latest` input additionally (re)creates a floating,
non-prerelease `latest` release at the same commit, so fresh machines can
fetch `releases/latest/download/<asset>` without a pinned tag.

A dry run shows candidates and existing-target conflicts without making
links, target directories, app-data, or history. Real linking preserves
existing destinations (including broken symlinks) and reports skips; it
rejects distinct sources targeting the same final destination **before any
write**. Before any write, every link run—dry runs included—also stops when a
planned destination **is the module directory, lies inside it, or contains it**,
because such a plan would link the module onto itself or delete it while
replacing a directory. If an individual link fails, later candidates still run,
successful links are recorded, and the command exits nonzero—there is no
rollback.
New YAML link history lives under `<app-data>/alma/history-v1/`; legacy
`moduleHashes.txt` and legacy hash records are neither read nor changed.
Go history is not a supported unlink mechanism.

`--force` (`-f`) replaces a destination that is an existing regular file,
symbolic link, or broken symlink instead of skipping it, and reports each one as
`Overwritten file:`, `Overwritten symlink:`, or `Overwritten directory:` so a
replacement never looks like an ordinary `Linking:` line. A symbolic link that
already points at the planned source is left untouched and reported as
`Already linked:`. Directories are still preserved under `--force`:
`--force-dirs` (long form only, implies `--force`) replaces them too and
**deletes their contents**. Only the final path component of a destination is
ever removed, a dry run previews the same actions without removing anything,
and replaced destinations are recorded in Go history like newly created links.
Nothing is backed up, and `unlink` cannot roll a replacement back.

## Environment and supported platforms

- Working directory: first existing `ALMA_WORKDIR`, then `WORKDIR`, then the
  invocation directory. Invalid overrides warn and are skipped.
- Configuration base: first existing `ALMA_CONFIG`, `XDG_CONFIG_HOME`,
  `~/.config`, then `ALMA_CONFIG_FALLBACK`; append `alma/repository.yml`.
  This selects a **base directory**, not a YAML file or the `alma` directory.
  Selecting an existing base with no YAML file does not search the next base.
- App-data base: first existing `ALMA_APP_DATA`, OS-local application-data
  directory, then `ALMA_APP_DATA_FALLBACK`; append `alma`. If all are absent,
  use the working directory. Real operations may create this directory;
  dry runs never do.

For repeatable Linux checks:

```sh
test -z "$(gofmt -l $(git ls-files '*.go'))"
go test ./... -count=1
go vet ./...
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/alma" ./cmd/alma
GOOS=windows GOARCH=amd64 go build -o "$tmp/alma.exe" ./cmd/alma
GOOS=darwin GOARCH=arm64 go build -o "$tmp/alma-darwin" ./cmd/alma
GOOS=freebsd GOARCH=amd64 go build -o "$tmp/alma-freebsd" ./cmd/alma
```

[CI](.github/workflows/ci.yml) also uploads binaries from each push and pull
request as workflow artifacts: Linux `386`, `amd64`, `arm`, `arm64` and Windows
`386`, `amd64`, `arm64` (with `.exe`). Go does not support `windows/arm`.
CI artifacts require a GitHub login to download; the manual draft release workflow
can publish publicly downloadable binaries. CI tests/vets/builds on native
Ubuntu and Windows, and runs the disposable rehearsal on Ubuntu and in a
Dockerized Linux job using [`Dockerfile.ci`](Dockerfile.ci) and
[`scripts/ci.sh`](scripts/ci.sh).

### Run tests in Docker

On Windows, use Docker Desktop in Linux containers mode. From the repository
root, build the image from your current checkout and run it after the build
succeeds:

```sh
docker build -f Dockerfile.ci -t alma2-ci .
docker run --rm alma2-ci
```

This runs formatting checks, the full Go test suite, `go vet`, a build, and the
fixture rehearsal. No bind mount or Windows symlink privileges are needed.
Rebuild the image after editing the source.

If dependency download fails with `x509: certificate signed by unknown authority`
on a network that inspects TLS, obtain the trusted CA bundle in PEM format from
your administrator. Pass it as a build secret rather than
turning off certificate verification. With `trusted-ca.pem` outside the
checkout, for example:

```sh
docker build --secret id=go_proxy_ca,src=../trusted-ca.pem -f Dockerfile.ci -t alma2-ci .
docker run --rm alma2-ci
```

The CA is available only during dependency download, not in the finished image.

## Manual releases

To prepare public downloads, open **Actions → Draft release → Run workflow** on
`main`. No version input is needed. The workflow tests the app, uses the same
seven-target build workflow as CI, and creates a **draft** GitHub Release with
all seven binaries. Its tag is `build-YYYYMMDD-<run number>`, based on UTC date
and that workflow's run number. Review the draft under **Releases**, edit its
name/notes if desired, then publish it to make the binaries downloadable without
a GitHub account. Do not rerun an already successful release workflow: its tag
already exists.

The native Linux, native Windows, and Docker jobs
[passed with fixture rehearsal](https://github.com/ADIX7/alma2/actions/runs/44154244613).
Linux tests include native shell/symlink coverage; Windows includes native
PowerShell and history checks. Windows symlink tests may skip without creation
privileges; permission tests may skip as root or where permissions cannot be
enforced. macOS and FreeBSD are **cross-built only**, not run natively.
See the [coverage audit](docs/coverage.md) for scenario-to-test references.

## Migration checklist (copies only; no real rollout authorization)

1. Inventory source modules and scripts **without executing them**. Never
   point a test at a real dotfile repository or destination.
2. Copy only reviewed, sanitized payload and YAML into a disposable
   repository; keep one direct-child directory per module. Convert any JSON
   offline into `repository.yml`/`.alma.yml`, then remove JSON from the copy.
3. Set fixture-only home/config/app-data/work/destination directories, or run
   `sh scripts/rehearse.sh` to verify the whole flow automatically.
4. Check `alma ls`, `info`, and `readme`; preview each module with
   `alma link <repo> <module> --dry-run`. Confirm absolute and quoted home
   targets, nested mappings, exclusions, README policy, and any collisions.
   Preview replacements with `--dry-run --force` and `--dry-run --force-dirs`
   before ever using them for real.
5. Only within the disposable fixture, run real `link`; inspect created
   symlinks and Go history, then repeat to confirm conflicts preserve existing
   destinations. Use `--force` and `--force-dirs` only against fixture
   destinations: they delete what they replace, nothing is backed up, and
   `unlink` cannot roll a replacement back. Do **not** run copied
   install/configure scripts.
6. Obtain separate, explicit authorization and a backup/rollback plan before
   any actual home-directory rollout. `unlink` cannot provide rollback.

Tests can use `internal/testutil.NewFixture(t)` for disposable home, config,
app-data, repository, target, work, binary, and temp directories. Its `RunCLI`
helper invokes an absolute binary directly from fixture work, captures exit
status, and supplies only fixture-valued environment variables (except Windows
`SystemRoot`). `PATH` points only to fixture binaries: no inherited user
configuration or shell is used.
