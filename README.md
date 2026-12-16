# limrun-hub

Run **iOS Simulators** on a remote Mac and **Android Emulators** on a remote Windows, Linux, or macOS host directly from **Gentle Shell GPUI** over Tailscale. `limrun-hub` compiles to a single, zero-CGo Go binary exposing an authenticated MCP Streamable HTTP server (`/mcp`), sandboxed binary uploads (`/v1/artifacts`), and live browser streaming previews via `expo-device-hub`.

## Quickstart (3 Steps)

### 1. Verify prerequisites and start `limrun-hub` on the emulator host

Check host tooling first (`adb`, `emulator`, `xcrun simctl`, `agent-device`, `expo-device-hub`):

```bash
limrun-hub doctor
```

Install the optional Node CLIs on the host if `doctor` reports them missing:

```bash
npm install -g agent-device expo-device-hub
```

Start the hub on your emulator host (use your Tailscale MagicDNS name for `--public-host` so preview URLs are reachable from your workstation):

**macOS (Apple Silicon — iOS Simulators + Android Emulators):**

```bash
export LIMRUN_TOKEN="$(openssl rand -hex 32)"
limrun-hub serve \
  --addr 0.0.0.0:8787 \
  --public-host mac-mini.tailnet.ts.net
```

**Windows (PowerShell — Android Emulators):**

```powershell
$env:LIMRUN_TOKEN = "replace-with-random-secret"
.\limrun-hub-windows-amd64.exe serve `
  --addr 0.0.0.0:8787 `
  --public-host win-dev.tailnet.ts.net
```

> **Local-only mode:** When binding to loopback (`127.0.0.1:8787`, the default), `LIMRUN_TOKEN` is optional. Binding outside loopback without a token is rejected at startup.

### 2. Connect from Gentle Shell (Windows/WSL or Linux)

Register the remote `limrun-hub` MCP endpoint in Gentle Shell:

```bash
gentle-shell mcp add limrun-hub \
  --transport http \
  --url "http://mac-mini.tailnet.ts.net:8787/mcp" \
  --header "Authorization: Bearer $LIMRUN_TOKEN"
```

Verify connectivity with `/healthz`:

```bash
curl -fsS http://mac-mini.tailnet.ts.net:8787/healthz
```

### 3. Boot a device and open the live preview in Gentle Shell GPUI

Ask your Gentle Shell agent to list and boot a device (or install the included skill at [`skills/limrun-hub/SKILL.md`](skills/limrun-hub/SKILL.md)):

1. Agent calls `device_list` and `device_boot` → receives an authenticated `previewUrl`.
2. Open the stream inside Gentle Shell GPUI's built-in browser:
   ```bash
   gentle-open "http://mac-mini.tailnet.ts.net:3400/?token=..."
   ```
3. Upload `.apk`, `.ipa`, or `.zip` builds to `POST /v1/artifacts`, install with `device_install`, and drive the UI semantically with `device_act`.

## Configuration

CLI flags on `limrun-hub serve` override environment variables.

| Environment Variable | CLI Flag | Default | Description |
|---|---|---|---|
| `LIMRUN_ADDR` | `--addr` | `127.0.0.1:8787` | HTTP listen address (`host:port`). |
| `LIMRUN_TOKEN` | `--token` | _(empty)_ | Bearer token for `/mcp` and `/v1/artifacts`. **Required** when binding outside loopback. |
| `LIMRUN_IDLE_TTL` | `--idle-ttl` | `30m` | Duration after which idle booted devices are automatically shut down. |
| `LIMRUN_PUBLIC_HOST` | `--public-host` | _(derived from bind host)_ | Public hostname/IP embedded in streaming `previewUrl` links (e.g. Tailscale MagicDNS). |
| `LIMRUN_HUB_PORT` | `--hub-port` | `3400` | Port used by supervised `expo-device-hub`. |
| `LIMRUN_ARTIFACT_DIR` | `--artifact-dir` | `$TMPDIR/limrun-hub-artifacts` | Directory where uploaded app binaries are staged. |
| `LIMRUN_MAX_ARTIFACT_MB` | `--max-artifact-mb` | `512` | Maximum upload size in MiB. |
| `LIMRUN_ANDROID_HOME` | `--android-home` | _(auto-discovered)_ | Explicit Android SDK root path (falls back to `ANDROID_HOME`, `ANDROID_SDK_ROOT`, and standard OS locations). |

## CLI Subcommands

| Command | Purpose |
|---|---|
| `limrun-hub serve [flags]` | Start the MCP Streamable HTTP server, artifact API, and idle device reaper. |
| `limrun-hub doctor [--json] [--android-home <dir>]` | Check `adb`, `emulator`, `ffmpeg`, `xcrun simctl`, `agent-device`, and `expo-device-hub`. Exits `0` when at least one device platform is usable. |
| `limrun-hub version` | Print build version and `GOOS/GOARCH`. |
| `limrun-hub help` | Print usage information. |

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

- **Fail-closed network binding**: starting on any non-loopback address without `LIMRUN_TOKEN` fails immediately before opening a socket.
- **Constant-time Bearer auth**: `/mcp` and `/v1/artifacts` validate tokens in constant time; raw tokens are never logged.
- **Zero shell interpolation**: all external tools (`adb`, `emulator`, `xcrun`, `agent-device`, `expo-device-hub`) execute via explicit argv slices (`exec.CommandContext`) with bounded output buffers.
- **Sandboxed artifact storage**: uploads enforce extension allowlisting (`.apk`, `.ipa`, `.zip`), byte-size caps, and random hex IDs to eliminate path traversal; host paths are omitted from API responses and errors.
- **Authenticated live previews**: `expo-device-hub` is supervised with `--require-token`.
- **Automatic idle cleanup**: booted devices shut down automatically after `LIMRUN_IDLE_TTL`.

## Building & Cross-Compilation

`limrun-hub` requires Go 1.24+ and uses `CGO_ENABLED=0` for static binaries.

```bash
# Build for your current OS/arch -> dist/limrun-hub
make build

# Cross-compile static binaries for Linux, Windows, and macOS Apple Silicon
make cross-build
# Produces:
#   dist/limrun-hub-linux-amd64
#   dist/limrun-hub-windows-amd64.exe
#   dist/limrun-hub-darwin-arm64

# Run tests and static analysis
make vet
make race
```

## Further Reading

- [Architecture & Security Design](docs/architecture.md) — hexagonal ports, Tailscale sequence flow, and v0.2 roadmap.
- [Gentle Shell Agent Skill](skills/limrun-hub/SKILL.md) — operational instructions for AI agents controlling remote devices.
