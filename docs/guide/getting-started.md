# Getting started

> Install codefit, verify the binary, connect it to your agent, and run the first
> audit. Everything on this page is the complete, current procedure — if a step
> here disagrees with the tool, that is a bug, and we treat it as one.

## Install

Two ways to install. **Option A (the release binary) is recommended** — it reports the
correct version and needs no Go toolchain.

### Option A — download the release binary (recommended)

> **Take `v0.3.0-alpha.3` or newer, and read this before clicking "latest".**
> GitHub's `/releases/latest` link **hides pre-releases**, so it points at **`v0.2.11`**
> (published 2026-12-12), the last release of the `0.2` line, which is now closed. It
> differs from `v0.2.10`, in what you run, by two fixes: it no longer ends `codefit mcp
> serve` on a SQL migration with an inline foreign key that has no column list (`pid
> INT REFERENCES p`), and it is built with Go `1.26.12`, which closes every
> standard-library vulnerability named on this page. It carries **none of the other corrections in `v0.3.0-alpha.3`** and none
> of the `0.3` work. `v0.2.10`, `v0.3.0-alpha.1` and `v0.3.0-alpha.2` end the server on
> that migration; `v0.3.0-alpha.3` and `v0.2.11` read it as a foreign key. Until
> `v0.2.11`, "latest" pointed at `v0.2.10`, built with Go `1.26.11`; until `v0.2.10`,
> it pointed at `v0.2.9`, built with Go `1.25.12`, a
> toolchain carrying **four standard-library vulnerabilities that codefit's own code
> calls** (`net/url`, `crypto/tls`, `encoding/asn1`, `net/http`). They are closed from
> `v0.3.0-alpha.1` on, along with `GO-2026-5024` in `golang.org/x/sys` that shipped
> inside the Windows binary. For the `0.3` line, pick the newest tag from the full
> [Releases](https://github.com/codefit-cli/codefit/releases) list, not the "latest"
> shortcut.
>
> **`v0.3.0-alpha.2` is the first tag that also carries the fixes for eleven more
> standard-library vulnerabilities, all closed in Go `1.26.11`.** They are separate
> from the four above: codefit's code calls them too, and they were published from
> October 2026 on against Go `1.25.13`, the version `v0.3.0-alpha.1` was built with
> (`net/http`, `crypto/tls`, `crypto/x509`, `net/textproto`). None of them has a
> `1.25.x` fix, so `v0.3.0-alpha.1` still carries them; the release workflow builds
> `v0.3.0-alpha.2` with Go `1.26.11`.
>
> **`v0.3.0-alpha.3` is the first tag built with Go `1.26.12`**, which closes three
> more standard-library vulnerabilities in `net/http` — `GO-2026-7049`,
> `GO-2026-7051` and `GO-2026-7052` — that codefit's code reaches through its OSV.dev
> client. `v0.2.10` and every earlier tag were built with `1.26.11` or older and
> carry them; `v0.2.11` is built with `1.26.12` too. Building `main` from a checkout
> with `make build` gets the same fixes on a local Go older than `1.26.12` (with the
> default `GOTOOLCHAIN=auto` it fetches
> `go1.26.12`) or on `1.26.12` itself; a newer local Go builds with itself — see
> Option B for the 1.27 line.
>
> `alpha` marks the phase, not the stability: it means Phase 3 is underway and `0.3.0`
> has not closed. What ships from `main` is gated the same way every release from
> `main` is — build, vet, race tests, lint, `govulncheck` and a four-target
> cross-compile — and, from
> `v0.3.0-alpha.2` on, vet and the full test suite also run under the build tags the
> release binary is built with, in CI and in the release workflow before it publishes.
> `v0.2.11`, cut from the `0.2` line, had no `govulncheck` run of its own; see its
> [CHANGELOG](../../CHANGELOG.md) entry.

Grab the archive for your platform from the
[Releases](https://github.com/codefit-cli/codefit/releases) page. This is the
tagged build, so `codefit version` reports the real version, and it needs no Go.

**Linux / macOS** (pick your target: `linux_amd64`, `linux_arm64`, `darwin_arm64`):

```bash
tar -xzf codefit_<version>_linux_amd64.tar.gz
sudo mv codefit /usr/local/bin/        # a directory on your PATH
chmod +x /usr/local/bin/codefit
```

**Windows** (`windows_amd64`): download `codefit_<version>_windows_amd64.zip`, extract it,
and put `codefit.exe` in a stable folder (e.g. `C:\tools\codefit\`). Optionally add
that folder to your `PATH`.

Verify the download against `checksums.txt` from the release —
`sha256sum -c checksums.txt` (Linux), `shasum -a 256 -c checksums.txt` (macOS), or
`Get-FileHash codefit_<version>_windows_amd64.zip -Algorithm SHA256` (Windows PowerShell).

### Option B — `go install` (needs Go 1.26.12+)

```bash
go install github.com/codefit-cli/codefit/cmd/codefit@latest
```

Heads up: this reports its version as `0.1.0-dev (commit none, built unknown)` because
`go install` does not embed release metadata — the version is injected by ldflags only
in the release build (GoReleaser) and in `make build`. The binary is **functionally
identical** to the release. For the tagged version, download from
[Releases](https://github.com/codefit-cli/codefit/releases) — the full list, since the
"latest" shortcut hides pre-releases — or build from a checkout with `make build`.

Which Go compiles that binary matters: its standard library goes inside it.
`@latest` resolves to `v0.2.11` (the module proxy skips pre-release tags; before
`v0.2.11`, it resolved to `v0.2.10`, which declares `go 1.26.11`, and before
`v0.2.10`, to `v0.2.9`, which asked only for Go 1.25). `v0.2.11`, `v0.3.0-alpha.3`
and `main` declare `go 1.26.12`, which also closes the three `net/http`
vulnerabilities `1.26.11` still carries (`GO-2026-7049`, `GO-2026-7051`,
`GO-2026-7052`). For `go install` your local Go treats the version
the tag declares (written *N* here) as it does for a checkout build (`make build`):

- **local Go older than *N***, default `GOTOOLCHAIN=auto`: it downloads and
  builds with Go *N*;
- **local Go newer than *N***: it builds with itself, so it carries whatever that
  version carries. On the 1.27 line, `1.27.0`–`1.27.3` still carry some of the
  vulnerabilities closed by `1.26.11`, and which 1.27 release closes the three
  closed by `1.26.12` was not checked;
- **older Go with `GOTOOLCHAIN=local`**: the build is refused (`requires go >=
  N (running go …; GOTOOLCHAIN=local)`).

`@latest` (`v0.2.11`) has the fix for the SQL migration crash described under
Option A, but none of the other corrections in `v0.3.0-alpha.3` and none of the `0.3`
work. To get those with `go install`, name the tag (`…/cmd/codefit@v0.3.0-alpha.3`)
instead of `@latest`.

### Verify the install

```bash
codefit version
# example output — your version, commit, and date will differ:
# release binary →  codefit <version> (commit <commit>, built <date>)
# go install     →  codefit v0.1.0-dev (commit none, built unknown)
```

A single static binary, no runtime dependencies (`CGO_ENABLED=0`), cross-compiling
to linux/amd64, linux/arm64, windows/amd64, darwin/arm64. There is no LLM or auth
to configure — codefit manages no models and no credentials.

## Quickstart

```bash
# 1. In your project, generate config + install codefit's skill for your agent(s)
codefit init

# 2. Register codefit as an MCP server for your agent (see "Connect codefit" below)

# 3. From your agent, in plain language:
#    "audit the endpoints in this project for IDOR and broken authorization"
```

`codefit init` writes a config for **any** root — it exits 0 whether or not it
recognizes the language. If it recognizes none, read the report: it names the
markers it looked for, says that no code is scanned in this project, and points
at the one dimension that still reaches it. If your project's schema lives in SQL
migrations rather than a Prisma `schema.prisma`, add the path yourself — codefit
does not detect migration directories yet, and the generated config says so where
the `database:` section would be:

```yaml
database:
  type: "postgresql" # postgresql | mysql | sqlserver
  schema_paths:
    - "db/migrations"
```

`type:` is optional and leaving it out has a consequence worth knowing: codefit
then parses the DDL as PostgreSQL without announcing the choice, so a MySQL or
SQL Server schema is silently mis-parsed and every DB finding afterwards reasons
over a schema you do not have. `sqlite` is the one value codefit refuses outright
rather than guessing at.

### `.codefit.yaml` is strict

codefit refuses a `.codefit.yaml` that holds a key the format does not declare, at
any depth: a misspelling (`test_severty`), a key at the wrong level
(`path_criticality` at the top instead of under `project`), an unknown dimension
under `report.score_weights`. A key codefit dropped would be a setting you believe
applies and does not — a misspelled `test_severity: keep` once made a blocked
project answer `blocked: false`. Every tool that reads the config answers an error
naming each such key by its path and line, all of them at once: remove it, or fix
its spelling or nesting. If the file also has an error that stops it from being read
at all — a wrong type, a duplicate key, a syntax error — only that error is shown,
and the unknown keys are reported once it is fixed.

An `ignore` section is refused the same way, with its own message: it has no effect
in this version of codefit — nothing reads `ignore.paths` or `ignore.findings`, so it
hides no finding and unblocks nothing. Remove it. To stop a finding from blocking,
accept it with `codefit-baseline-accept` (see [Accepted findings](tools.md#accepted-findings)).

`codefit init --force` over a config codefit refuses says so in its report, with
the same error, and still writes the new file — anything the old one set that the
new one does not carry is gone, so compare the two before you commit.

YAML anchors, aliases and merge keys keep working on declared keys. An anchor hosted
on a key of its own (`defaults: &d …`) is an undeclared top-level key and is refused:
put the anchor on the first declared key that uses it.

What this does not catch ([ADR 0101](../decisions/0101-the-config-format-is-strict-and-ignore-is-rejected.md)):
a declared key that no code reads still loads and still does nothing
(`sensors.security.enabled: false` still scans; `version`, `report.output`,
`baseline.file`, `mcp.*` and `database.orm` are not read); a second YAML document
in the file (after `---`) is never read; and a value is checked only where codefit
validates it — a `path_criticality` glob that matches nothing is valid.

The agent loads codefit's skill, calls `codefit-scan-all`, reads the three buckets
(every endpoint named with what it takes to rank it), pulls the full concerns of the
ones worth pursuing with `codefit-scan-endpoint`, reasons the surface with your
project's context, and reports back. It then **records what it concluded** with
`codefit-baseline-record-verdict`, so the reasoning survives the conversation
instead of being redone from zero next time — and so the next scan can hand it
back with `baseline.reasoned_items`. When you decide an item is a false positive
it calls `codefit-baseline-accept` with your reason; after a fix it calls
`codefit-baseline-prune`. You never leave the agent, and codefit never touches
your code.

**Recording is not deciding.** An agent's verdict is a recommendation on the
record: it is stamped `by: agent`, it never acknowledges an item, and two agents
disagreeing keeps both verdicts and raises the disagreement to you rather than
picking a winner. Only a human accepts. What a confirmed `vulnerable` verdict
*does* do is count toward the score — see [The baseline model](../../README.md#the-memory-the-project-keeps).

## Connect codefit

Register codefit as a local (stdio) MCP server. The config blocks need the **absolute
path** to the binary unless it is on the agent process's `PATH`. codefit is stateless —
the project root is passed per call as the `root` tool argument, so the server needs no
`cwd`.

### Finding the binary path

**Linux / macOS:**

```bash
which codefit                        # if it's on your PATH
echo "$(go env GOPATH)/bin/codefit"  # if you used `go install`
```

**Windows (PowerShell):**

```powershell
where.exe codefit                    # if it's on your PATH
Write-Output "$(go env GOPATH)\bin\codefit.exe"   # if you used `go install`
```

With the release binary, the path is wherever you placed it (e.g.
`C:\tools\codefit\codefit.exe`).

> **Windows path gotcha (this is the one that bites):** in JSON (`.mcp.json`,
> `opencode.json`) a Windows path must use **double backslashes**
> (`"C:\\Users\\you\\go\\bin\\codefit.exe"`) or **forward slashes**
> (`"C:/Users/you/go/bin/codefit.exe"`). A single backslash is an invalid JSON escape
> and silently breaks the config. The same applies to TOML basic strings (Codex), or
> use a single-quoted literal string there: `'C:\Users\you\go\bin\codefit.exe'`.

In every Windows example below, **replace `you` with your Windows username** and point
the path at wherever codefit actually lives.

**Claude Code** — `.mcp.json` (project) or `claude mcp add`:

Linux / macOS:

```json
{
  "mcpServers": {
    "codefit": { "type": "stdio", "command": "/usr/local/bin/codefit", "args": ["mcp", "serve"] }
  }
}
```

Windows:

```json
{
  "mcpServers": {
    "codefit": { "type": "stdio", "command": "C:\\Users\\you\\go\\bin\\codefit.exe", "args": ["mcp", "serve"] }
  }
}
```

**OpenCode** — `opencode.json`:

Linux / macOS:

```json
{
  "mcp": {
    "codefit": { "type": "local", "command": ["/usr/local/bin/codefit", "mcp", "serve"], "enabled": true }
  }
}
```

Windows:

```json
{
  "mcp": {
    "codefit": { "type": "local", "command": ["C:\\Users\\you\\go\\bin\\codefit.exe", "mcp", "serve"], "enabled": true }
  }
}
```

**Codex** — `~/.codex/config.toml`:

Linux / macOS:

```toml
[mcp_servers.codefit]
command = "/usr/local/bin/codefit"
args = ["mcp", "serve"]
```

Windows (single-quoted literal string — no backslash escaping needed):

```toml
[mcp_servers.codefit]
command = 'C:\Users\you\go\bin\codefit.exe'
args = ["mcp", "serve"]
```

Then run `codefit init` in the project. It detects Codex by a **project-local
`.codex/`** dir (not the global config); if Codex is only configured globally,
`init` writes the skill to the standard `.agents/skills/codefit/` location and
tells you so.

