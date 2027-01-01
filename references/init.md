# init — workspace setup and verification

`preflight` reports the runtime data root state. Run `init` when it asks, and again whenever the environment is suspect. `init` is idempotent. CLI runner: `SKILL.md` §Invocation. Env files never live inside the skill package — upgrades replace the package.

## First-time setup

`preflight` returns the setup steps as its `message`. Follow it. When you ask for the runtime data root path, recommend the media share root so `.media-curator/` lives under it by default.

Ask three path facts in ONE turn. First: this host's share-root mount (new or existing runtime root). Second: the qBit-side download root (for example `/downloads`). Third: this host's mount of that root. Then run ONE command: `init --runtime-root <path> --qbit-root <path> --qbit-mount <path>`. No follow-up question and no second init invocation.

Hard rule: when `no_runtime_root`, go straight to the user for the runtime root path. Never search the host's drives, home directory, or temp folders for an existing root.

Setup runs once per host. Stage 0 order: init → user hand-edits secrets → fill `CONTEXT.md` and remove the template marker → `init --live` verification.

Two files exist on every setup: per-host config `~/.config/media-curator/config.json` and shared env `<runtime_root>/.media-curator/.env`. Shapes and keys: `formats.md` (§Path vocabulary, §Context file). Secrets never flow through chat. Point the user at the share env file and the line for each secret key. The user types them there. The agent never writes a secret. Load order for secrets: real environment > share env. Earlier sources win.

`init` seeds the share env from `env.sample` minus per-host keys when absent, and seeds `config.json` with a JSON merge that never overwrites an existing key. `--qbit-root` fills `qbit_root` and `--qbit-mount` fills `qbit_mount` when the key is absent. `init --live` queries Notion and qBittorrent: compare live Notion `Destination` values with the top-level folders under the runtime root. Report every live value whose folder `<runtime_root>/<Destination>` is missing.

## Preflight states

| State | Meaning | Next step |
|---|---|---|
| `no_runtime_root` | `runtime_root` is not set in `config.json` and the invocation passes no `--runtime-root` flag | Ask the user for the runtime root path, then run `init --runtime-root <path>` |
| `runtime_root_missing` | The configured path is not an existing directory | Ask the user to state this host's mount path |
| `needs_init` | The root exists, `.media-curator/` is missing | Ask the user to approve the path, then run `init --runtime-root <path>` |
| `needs_context` | `CONTEXT.md` is missing or still carries the template marker | Run `init --runtime-root <path>` to seed a missing skeleton, fill it, remove the template marker |
| `ready` | Setup is complete | Report the observed state and suggest one next step |

When `config.missing` is non-empty, `preflight` exits 1 and asks for the missing items before any task. Exit 0 with empty `config.missing` means fully ready. Live ping interpretation: 401 = bad token. DNS failure = wrong host. Refused = service down. Report to the user. Do not retry blindly.

## Stop conditions specific to init

- runtime_root missing or not a directory.
- Required secret or config key absent.
- A live Notion `Destination` value has no matching folder `<runtime_root>/<Destination>`.
- The `CONTEXT.md` template marker is still present.
