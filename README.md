[![skills.sh](https://skills.sh/b/markmybytes/media-curator)](https://skills.sh/markmybytes/media-curator)

# media-curator

Agent-led media organization skill. The agent reads [`SKILL.md`](SKILL.md) and drives the workflow. The Go CLI `mc` does the deterministic work between the Notion tracker, qBittorrent, and the Jellyfin library.

## Install

Skill (agent instructions):

```bash
npx skills add markmybytes/media-curator
```

CLI (`mc`), Linux/macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/markmybytes/media-curator/main/install.sh | bash
# or pin a release tag:
curl -fsSL https://raw.githubusercontent.com/markmybytes/media-curator/main/install.sh | bash -s -- v1.2.3
```

The installer detects OS/arch, downloads `mc_<os>_<arch>`, verifies its SHA-256 against the asset `digest` in the GitHub release API, and installs to `/usr/local/bin` (fallback `~/.local/bin`).

Windows:

```bat
curl.exe -fsSL -o install.bat https://raw.githubusercontent.com/markmybytes/media-curator/main/install.bat && install.bat
```

`install.bat` verifies the SHA-256 against the release asset digest and installs to `%USERPROFILE%\.local\bin`. If that directory is not on your user Path, it prints manual instructions. To pin a release tag: `install.bat v1.2.3`.

Manual fallback: download `mc_windows_amd64.exe` from [Releases](https://github.com/markmybytes/media-curator/releases) and verify its SHA-256 against the digest shown on the release page:

```powershell
certutil -hashfile mc_windows_amd64.exe SHA256
```

Or:

```bash
go install github.com/markmybytes/media-curator/cmd/mc@latest
```

## Usage

Start with [`SKILL.md`](SKILL.md). It is the entry point the agent follows. For CLI commands, run:

```bash
mc --help
```

## Development

```bash
go test ./...
go vet ./...
```

The release workflow stamps each binary with `-X main.version=<tag>` (source: `var version = "dev"` in `cmd/mc/main.go`). `mc --version` reports it.

## Releasing

Tag a release after CI is green on `main` (the release workflow calls the reusable CI workflow from `@main`, so `main` must already contain it):

```bash
git tag v1.0.0 && git push origin v1.0.0
```

The workflow builds `mc_<os>_<arch>[.exe]` for windows/linux/darwin (amd64+arm64) and publishes them to a GitHub Release (`-alpha`/`-beta`/`-rc` tags become prereleases). Upgrade any installed `mc` by re-running `install.sh` / `install.bat` (or `go install …@latest`).

## License

GPL-3. See [`LICENSE`](LICENSE).
