# gentle-mobile-hub Architecture

`gentle-mobile-hub` is a single, zero-CGo Go daemon that exposes remote iOS Simulators and Android Emulators over MCP (Streamable HTTP) and live streaming previews. It lets developers on Windows or Linux using Gentle Shell GPUI build, install, inspect, and control mobile apps running on a remote macOS, Linux, or Windows host over Tailscale.

## Core Design at a Glance

| Layer | Package | Responsibility |
|---|---|---|
| Domain core | `internal/domain` | Platform-agnostic types, sentinel errors, and hexagonal port interfaces. |
| Configuration | `internal/config` | Environment parsing (`GENTLE_MOBILE_*`) and fail-closed startup validation. |
| Process boundary | `internal/execx` | Safe subprocess execution via `exec.CommandContext` with bounded output capture. |
| Device providers & lifecycle | `internal/provider` | Android (`emulator`/`adb`), iOS (`xcrun simctl`), and idle TTL reaper. |
| UI automation & streaming | `internal/driver`, `internal/stream` | `agent-device` semantic actions and `expo-device-hub` supervised previews. |
| HTTP & MCP transport | `internal/artifacts`, `internal/server` | Sandboxed binary uploads, Bearer auth middleware, and Go MCP SDK endpoint (`/mcp`). |
| CLI entrypoint | `cmd/gentle-mobile-hub` | Subcommands `serve`, `doctor`, and `version` wiring adapters into ports. |

## Hexagonal Architecture

Every external dependency sits behind an interface in `internal/domain/ports.go`. Domain logic and HTTP/MCP handlers depend only on ports, making platform adapters replaceable and unit-testable without real emulators or simulators.

```mermaid
flowchart LR
    subgraph Inbound["Inbound Adapters"]
        MCP["MCP Streamable HTTP (/mcp)"]
        HTTP["Artifact Upload (POST /v1/artifacts)"]
        HEALTH["Health Endpoint (GET /healthz)"]
        CLI["CLI (serve, doctor, version)"]
    end

    subgraph Core["Domain Core (internal/domain)"]
        DM["DeviceManager Port"]
        DP["DeviceProvider Port"]
        UI["UIDriver Port"]
        SH["StreamHub Port"]
        AS["ArtifactStore Port"]
        CR["CommandRunner Port"]
    end

    subgraph Outbound["Outbound Adapters"]
        AND["Android Provider (adb, emulator)"]
        IOS["iOS Provider (xcrun simctl)"]
        AD["agent-device UI Driver"]
        EDH["expo-device-hub Supervisor"]
        FS["Sandboxed Artifact Store"]
        EXEC["OSRunner (internal/execx)"]
    end

    MCP --> DM
    MCP --> UI
    HTTP --> AS
    CLI --> DM
    CLI --> SH

    DM --> DP
    DM --> SH
    DP --> AND
    DP --> IOS
    UI --> AD
    SH --> EDH
    AS --> FS

    AND --> CR
    IOS --> CR
    AD --> CR
    EDH --> CR
    CR --> EXEC
```

## End-to-End Data Flow (Windows/WSL ↔ Remote Host over Tailscale)

Gentle Shell GPUI runs on the developer's local workstation (Windows/WSL or Linux) and connects over a private Tailscale MagicDNS hostname to `gentle-mobile-hub` running on a remote macOS, Linux, or Windows machine.

```mermaid
sequenceDiagram
    participant User as Gentle Shell GPUI (Windows/WSL)
    participant Tailscale as Tailscale Private Mesh
    participant Hub as gentle-mobile-hub Daemon (Remote Mac/Linux/Win)
    participant Sim as iOS Simulator / Android Emulator
    participant Stream as expo-device-hub (Token Auth)

    User->>Tailscale: POST /v1/artifacts (.apk or one simulator .app in a ZIP + Bearer token)
    Tailscale->>Hub: Forward upload
    Hub-->>User: 201 Created {id, filename, sizeBytes}

    User->>Tailscale: MCP device_boot (platform, idOrName)
    Tailscale->>Hub: Invoke DeviceManager.Boot
    Hub->>Sim: Boot device (simctl / emulator)
    Hub->>Stream: EnsureRunning (--require-token)
    Hub-->>User: BootResult {device, previewUrl, streamPort}

    User->>Stream: Open sensitive shared dashboard URL privately in GPUI
    Stream-->>User: Live interactive device video stream

    User->>Tailscale: MCP device_install (artifactId) & device_act (snapshot/press/fill)
    Tailscale->>Hub: Install binary & execute agent-device action
    Hub->>Sim: Apply action without shell interpolation
    Hub-->>User: ActionResult (text output or PNG screenshot)
```

## Security Model

Security defaults are fail-closed so exposing the daemon over a network requires explicit authentication.

| Control | Enforcement |
|---|---|
| Bearer token auth | Constant-time token comparison against `GENTLE_MOBILE_TOKEN` on `/mcp` and `/v1/artifacts`. |
| Loopback guard | `config.Validate()` rejects starting on any non-loopback `GENTLE_MOBILE_ADDR` (anything other than `127.0.0.1`, `localhost`, `[::1]`) when `GENTLE_MOBILE_TOKEN` is empty. |
| Zero shell interpolation | All external commands run through `internal/execx.OSRunner` using `exec.CommandContext(ctx, name, args...)` with explicit argv slices—never `sh -c` or `cmd /c`. |
| Bounded command I/O | `OSRunner` caps stdout and stderr capture at 2 MiB per stream so runaway child logs cannot exhaust daemon memory. |
| Artifact sandboxing | `POST /v1/artifacts` enforces extension allowlisting (`.apk`, `.ipa`, `.zip`), byte-size caps (`GENTLE_MOBILE_MAX_ARTIFACT_MB`, default `512` MiB), and server-generated random IDs to eliminate path traversal. Local storage paths are omitted from JSON responses. |
| Idle TTL reaper | Booted simulators and emulators track last activity via `DeviceManager.Touch` and automatically shut down after `GENTLE_MOBILE_IDLE_TTL` (default `30m`). |
| Stream preview auth | `expo-device-hub` runs with `--require-token` and builds URLs using `GENTLE_MOBILE_PUBLIC_HOST` (for example a Tailscale MagicDNS hostname). |

## Roadmap: v0.1 vs v0.2

| Area | v0.1 (MVP) | v0.2 (Planned) |
|---|---|---|
| Transport & Auth | Streamable HTTP MCP (`/mcp`), static `GENTLE_MOBILE_TOKEN`, Tailscale mesh | mTLS / per-client scoped tokens, audit event log |
| Device Platforms | Local Android Emulator (`adb`/`emulator`), macOS iOS Simulator (`xcrun simctl`) | Physical USB/Wi-Fi devices, multi-host pool routing |
| Artifact Handling | Direct HTTP upload (`POST /v1/artifacts`) with temp sandbox cleanup | Content-addressed build cache and resumable chunked uploads |
| Streaming & Control | Supervised `expo-device-hub` + `agent-device` semantic UI actions | Native WebRTC/H.264 stream adapter and multi-device session locks |
| Observability | `doctor` CLI checks, `/healthz`, structured logs | Prometheus metrics and OpenTelemetry traces |
