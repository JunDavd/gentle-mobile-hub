# gentle-mobile-hub

Run **iOS Simulators** on a remote Mac and **Android Emulators** on a remote Windows, Linux, or macOS host directly from **Gentle Shell GPUI** over Tailscale. `gentle-mobile-hub` compiles to a single, zero-CGo Go binary exposing an authenticated MCP Streamable HTTP server (`/mcp`), sandboxed binary uploads (`/v1/artifacts`), and live browser streaming previews via `expo-device-hub`.

> **Note:** `gentle-mobile-hub` is an independent open-source community project built to integrate with Gentle Shell and is not officially affiliated with or endorsed by Gentle Shell / Gentleman Programming.

## Install

There are two halves: the **server** runs on the machine with the simulators (a rented Mac for iOS, any Windows/Linux/macOS host for Android), and the **Gentle Shell package** runs on your own Windows/WSL or Linux machine.

| Where | What | Command |
|---|---|---|
| Emulator host (macOS/Linux) | Server binary, checksum-verified | `curl -fsSL https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.sh \| sh` |
| Emulator host (macOS/Linux) | Server via Homebrew | `brew install JunDavd/tap/gentle-mobile-hub` |
| Emulator host (Windows) | Server binary, checksum-verified | `irm https://github.com/JunDavd/gentle-mobile-hub/releases/latest/download/install.ps1 \| iex` |
| Your machine | Gentle Shell package (skills + `/mobile` extension) | `gentle-shell -- install git:github.com/JunDavd/gentle-mobile-hub` (or `pi install git:github.com/JunDavd/gentle-mobile-hub`) |

`install.sh` accepts `VERSION=v0.2.0` and `INSTALL_DIR=...` (default `~/.local/bin`); `install.ps1` accepts `-Version`, `-InstallDir` and `-AddToPath`. Both refuse to install when the download does not match the release `SHA256SUMS`. Prefer reading a script before piping it to a shell. With Go 1.24+ you can also run `go install github.com/JunDavd/gentle-mobile-hub/cmd/gentle-mobile-hub@latest`.

### The `/mobile` extension

The package registers the hub as an MCP server automatically when `GENTLE_MOBILE_TOKEN` is set in the environment and a hub URL is known. The token is read from the environment only; it is never written to disk.

| Command | What it does |
|---|---|
| `/mobile setup [url]` | Saves the hub URL (for example `http://mac-mini.tailnet.ts.net:8787`) to `~/.config/gentle-mobile-hub/client.json`, checks `/healthz` and Tailscale, and registers the MCP server. `GENTLE_MOBILE_URL` overrides the saved URL. |
| `/mobile status` | Shows the URL and its source, whether the token is set, hub health and version, and whether authenticated `tools/list` works (401 means a missing or mismatched token). |
| `/mobile run app.apk [app.zip]` | Uploads an Android `.apk` and/or a ZIP with one iOS Simulator `.app`, then asks the agent to boot one device per platform, install, and open the live previews side by side. You build the app (for iOS without a Mac: EAS Build with a simulator profile). |

The agent also gets a `mobile_upload_artifact` tool, so it can stage builds without ever handling the token.

#### Which hub URLs are accepted

The token travels as a `Bearer` header, so the extension accepts plain `http://` only where that header never crosses a network in clear text:

| URL | Accepted | Why |
|---|---|---|
| `https://...` | Always | TLS encrypts it |
| `http://` to `localhost` / `127.x` / `[::1]` | Yes | Never leaves the machine |
| `http://` to the WSL gateway (for example `http://172.22.16.1:8787`, detected automatically in WSL's default NAT mode) | Yes | A hub on the Windows side of the same PC; traffic never leaves it. In mirrored mode the gateway is your router, so use `http://127.0.0.1:8787` instead |
| `http://` to `*.ts.net`, `100.64.0.0/10` or `fd7a:115c:a1e0::/48` | Yes | Tailscale encrypts it with WireGuard between your devices |
| Any other `http://` (a LAN IP, a public domain) | No | The token would travel in clear text; use the Tailscale name or `https://` |

Use the hub's Tailscale name or `100.x` address, not its LAN IP: a LAN IP bypasses Tailscale even when it is installed. `100.64.0.0/10` and `*.ts.net` are trusted by address; keep Tailscale connected on the client so they actually route through the tailnet. If you want TLS on the tailnet as well, `tailscale serve --bg --https=443 http://localhost:8787` on the hub gives it a valid certificate for `https://<machine>.<tailnet>.ts.net`.

`mobile_upload_artifact` only uploads files under the current working directory, after following symlinks. Use `/mobile run` for builds stored elsewhere.

## Quickstart (3 Steps)

### 1. Install, verify prerequisites, and start `gentle-mobile-hub` on the emulator host

Install the server with one of the commands in [Install](#install).

Choose a platform and install its tools on the host:

| Platform | Base | Live preview | Automation |
|---|---|---|---|
| Android | Android SDK: `adb`, `emulator` | `expo-device-hub` and `ffmpeg` on PATH | `agent-device` |
| iOS | macOS with Xcode: `xcrun simctl` | `expo-device-hub` | `agent-device` |

Install the two Node CLIs and check readiness:

```bash
npm install -g agent-device expo-device-hub
gentle-mobile-hub doctor
```

Exit `0` means at least one platform has all three capabilities. In `doctor --json`, `androidUsable` and `iosUsable` indicate base tools only. Check `androidPreview`, `iosPreview`, and `automation` before relying on `ready` for your chosen platform.

Generate one random secret in a password manager. Load **the same value** as `GENTLE_MOBILE_TOKEN` on the server and client using your secret manager. Never paste it into commands or configuration. Start the server with its Tailscale MagicDNS name for preview links. The examples listen on all interfaces; restrict ports 8787 and 3400 to trusted peers.

**macOS (Apple Silicon — iOS Simulators + Android Emulators):**

```bash
: "${GENTLE_MOBILE_TOKEN:?Load the server token first}"
gentle-mobile-hub serve \
  --addr 0.0.0.0:8787 \
  --public-host mac-mini.tailnet.ts.net
```

**Windows (PowerShell — Android Emulators):**

```powershell
if (-not $env:GENTLE_MOBILE_TOKEN) { throw "Load the server token first" }
.\gentle-mobile-hub-windows-amd64.exe serve `
  --addr 0.0.0.0:8787 `
  --public-host win-dev.tailnet.ts.net
```

> **Local-only mode:** When binding to loopback (`127.0.0.1:8787`, the default), `GENTLE_MOBILE_TOKEN` is optional. Binding outside loopback without a token is rejected at startup.

### 2. Connect from Gentle Shell (Windows/WSL or Linux)

With the package installed, export `GENTLE_MOBILE_TOKEN` before launching Gentle Shell and run `/mobile setup http://<HOST>:8787`, then `/mobile status`. The manual registration below works without the package.

Replace `<HOST>` with the host's private DNS name **before running**. Register the variable name, not its value. Launch Gentle Shell with the client variable exported, including on subsequent launches.

```bash
gentle-shell mcp add gentle-mobile-hub --url http://<HOST>:8787/mcp --bearer-token-env-var GENTLE_MOBILE_TOKEN
```

Verify authentication from the client. Use the same host as above. Expect five tools in `result.tools`, including `device_boot`. A 401 means the token is missing or mismatched. `GET /healthz` checks liveness only.

```bash
GENTLE_MOBILE_URL=http://mac-mini.tailnet.ts.net:8787
printf 'Authorization: Bearer %s\n' "${GENTLE_MOBILE_TOKEN:?Load the client token first}" |
  curl -fsS "$GENTLE_MOBILE_URL/mcp" -H @- \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    --data '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

### 3. Boot a device and open the live preview in Gentle Shell GPUI

Ask your Gentle Shell agent to list and boot a device (or install the included skill at [`skills/gentle-mobile-hub/SKILL.md`](skills/gentle-mobile-hub/SKILL.md)):

1. Agent calls `device_list` and `device_boot` → receives an authenticated `previewUrl`.
2. Open the returned URL privately in GPUI. **Treat it as a secret**: it grants access to a shared Expo dashboard, not just the booted device. Never log or share it.
3. Upload an Android `.apk` or a ZIP containing exactly one top-level iOS Simulator `.app` (no links or extra top-level files, up to 50,000 entries and 2 GiB expanded) to `POST /v1/artifacts`. An uploaded physical-device `.ipa` cannot be installed on a simulator. Pass the returned `id` as `artifactId` to `device_install`, then drive the UI with `device_act`.

## Configuration

CLI flags on `gentle-mobile-hub serve` override environment variables.

| Environment Variable | CLI Flag | Default | Description |
|---|---|---|---|
| `GENTLE_MOBILE_ADDR` | `--addr` | `127.0.0.1:8787` | HTTP listen address (`host:port`). |
| `GENTLE_MOBILE_TOKEN` | `--token` | _(empty)_ | Bearer token for `/mcp` and `/v1/artifacts`. **Required** when binding outside loopback. |
| `GENTLE_MOBILE_BOOT_TIMEOUT` | — | `3m` | Positive timeout for Android system boot or iOS bootstatus, including discovery. Retry `device_boot` after a timeout; the device may still be starting. |
| `GENTLE_MOBILE_IDLE_TTL` | `--idle-ttl` | `30m` | Duration after which idle booted devices are automatically shut down. |
| `GENTLE_MOBILE_PUBLIC_HOST` | `--public-host` | _(derived from bind host)_ | Public hostname/IP embedded in streaming `previewUrl` links (e.g. Tailscale MagicDNS). |
| `GENTLE_MOBILE_HUB_PORT` | `--hub-port` | `3400` | Port used by supervised `expo-device-hub`. |
| `GENTLE_MOBILE_ARTIFACT_DIR` | `--artifact-dir` | `$TMPDIR/gentle-mobile-hub-artifacts-*` | Directory where uploaded app binaries are staged. |
| `GENTLE_MOBILE_MAX_ARTIFACT_MB` | `--max-artifact-mb` | `512` | Maximum upload size in MiB. |
| `GENTLE_MOBILE_ANDROID_HOME` | `--android-home` | _(auto-discovered)_ | Explicit Android SDK root path (falls back to `ANDROID_HOME`, `ANDROID_SDK_ROOT`, and standard OS locations). |

## CLI Subcommands

| Command | Purpose |
|---|---|
| `gentle-mobile-hub serve [flags]` | Start the MCP Streamable HTTP server, artifact API, and idle device reaper. |
| `gentle-mobile-hub doctor [--json] [--android-home <dir>]` | Check `adb`, `emulator`, `ffmpeg`, `xcrun simctl`, `agent-device`, and `expo-device-hub`. Exits `0` only for a platform with base tools, preview and automation; incomplete hosts exit `1`. |
| `gentle-mobile-hub version` | Print build version and `GOOS/GOARCH`. |
| `gentle-mobile-hub help` | Print usage information. |

## MCP Tools

Served via Streamable HTTP at `POST /mcp` using the official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk`).

| Tool | Inputs | Description |
|---|---|---|
| `device_list` | `platform?` (`android` \| `ios`) | List configured and running Android emulators and iOS simulators. |
| `device_boot` | `platform`, `device` | Boot a device by ID or name and return its authenticated `previewUrl` and `streamPort`. |
| `device_install` | `platform`, `deviceId`, `artifactId?`, `artifactPath?` | Install a staged artifact (`artifactId`, preferred for remote clients) or host file (`artifactPath`). |
| `device_act` | `platform`, `deviceId`, `action`, `target?`, `text?`, `packageId?`, `timeoutSeconds?` | Execute semantic UI actions (`snapshot`, `press`, `fill`, `open`, `screenshot`, `logs`) via `agent-device`. |
| `device_shutdown` | `platform`, `deviceId` | Stop a running emulator or simulator and clear idle tracking. |

## HTTP Endpoints

| Method & Path | Auth | Description |
|---|---|---|
| `GET /healthz` | None | Liveness probe returning `{"status":"ok","version":"..."}`. |
| `POST /mcp` | Bearer token | Official Go MCP Streamable HTTP endpoint exposing the 5 device tools. |
| `POST /v1/artifacts` | Bearer token | Upload `.apk`, `.ipa`, or `.zip` via `multipart/form-data` (`file` field) or raw body (`X-Filename` header). Returns `201 Created` with random hex `id`. |
| `DELETE /v1/artifacts/{id}` | Bearer token | Delete a staged artifact by ID (`204 No Content`). |

## Security Model

- **Fail-closed network binding**: starting on any non-loopback address without `GENTLE_MOBILE_TOKEN` fails immediately before opening a socket.
- **Constant-time Bearer auth**: `/mcp` and `/v1/artifacts` validate tokens in constant time; raw tokens are never logged.
- **Zero shell interpolation**: all external tools (`adb`, `emulator`, `xcrun`, `agent-device`, `expo-device-hub`) execute via explicit argv slices (`exec.CommandContext`) with bounded output buffers.
- **Sandboxed artifact storage**: uploads enforce extension allowlisting (`.apk`, `.ipa`, `.zip`), byte-size caps, and random hex IDs to eliminate path traversal; host paths are omitted from API responses and errors.
- **Authenticated live previews**: `expo-device-hub` is supervised with `--require-token`.
- **Automatic idle cleanup**: booted devices shut down automatically after `GENTLE_MOBILE_IDLE_TTL`.

## Building & Cross-Compilation

`gentle-mobile-hub` requires Go 1.24+ and uses `CGO_ENABLED=0` for static binaries.

```bash
# Install directly from GitHub
go install github.com/JunDavd/gentle-mobile-hub/cmd/gentle-mobile-hub@latest

# Build for your current OS/arch -> dist/gentle-mobile-hub
make build

# Cross-compile static binaries for Linux, Windows, and macOS Apple Silicon
make cross-build
# Produces:
#   dist/gentle-mobile-hub-linux-amd64
#   dist/gentle-mobile-hub-windows-amd64.exe
#   dist/gentle-mobile-hub-darwin-arm64

# Run tests and static analysis
make vet
make race
```

## Releasing

`make release-assets VERSION=v0.2.0` builds the binaries for macOS (arm64/amd64), Linux (amd64/arm64) and Windows (amd64) into `dist/release/` with `SHA256SUMS`, both installers and the Homebrew formula. Pushing a `v*` tag runs `.github/workflows/release.yml`, which tests, builds and publishes the GitHub release, and updates `JunDavd/homebrew-tap` when the `HOMEBREW_TAP_TOKEN` secret exists. See [docs/publishing.md](docs/publishing.md) for the Gentle Hub listing checklist.

## Further Reading

- [Running the hub on an EC2 Mac](docs/ec2-mac.md) — costs, quota, provisioning script and session checklist for iOS without owning a Mac.
- [Architecture & Security Design](docs/architecture.md) — hexagonal ports, Tailscale sequence flow, and v0.2 roadmap.
- [Gentle Shell Agent Skill](skills/gentle-mobile-hub/SKILL.md) — operational instructions for AI agents controlling remote devices.

## Expo Android sessions on WSL

Use a trusted Expo checkout, a dedicated **stopped** AVD with a compatible Android
**development build** already installed, and Windows GPUI with Android preview and
automation configured. This does not compile apps or use Expo Go. The WSL client
runs Metro locally; the Windows MCP server receives device operations, not source files.

Build in this repository, then run from your Expo app or workspace:

```bash
mkdir -p ~/.local/bin
go build -o ~/.local/bin/expo-session ./cmd/expo-session
# Optional: copy skills/expo-session/SKILL.md to ~/.agents/skills/expo-session/SKILL.md
cd /path/to/trusted/workspace
expo-session start
```

- Requires WSL NAT, localhost forwarding, Windows Node on PATH, Android SDK, the
  local Expo CLI and a private `/run/user/<uid>`. The Windows hub must listen on
  the private WSL gateway (MCP 8787, Expo 3400). Use `GENTLE_MOBILE_TOKEN` for that
  trusted hub or an existing `~/.local/bin/gentle-mobile-wsl header <gateway>` helper.
  Do not expose these ports publicly. Expo config may execute local project code.
- If several apps share a root Expo CLI, run `expo-session start --workspace . --project apps/mobile`. Trust the whole workspace first: Expo config executes local code. The app path must be relative to that root and resolve inside it. With `--project` alone, discovery never searches above the supplied directory.
- Select a stopped AVD with `--device Pixel_API_35`.
  Use `--port 8090` for a specific free port. For build variants, pass the installed
  `--package org.example.dev --scheme exp+example` instead of the detected defaults.
- `Ready:` means the dev client connected and GPUI opened the preview, not that the
  app has finished rendering. Edit locally for Fast Refresh. Stop with Ctrl+C or
  `expo-session stop` from another terminal. Wait for the start process to exit:
  boot may still be in flight. The shared hub stays up. Use one session per WSL
  user; keep the selected AVD and Metro port exclusive during use. After a crash,
  inspect the device, port and runtime socket before starting again.
