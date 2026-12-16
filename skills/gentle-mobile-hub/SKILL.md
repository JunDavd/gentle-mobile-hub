---
name: gentle-mobile-hub
description: "Trigger: remote iOS simulator, remote Android emulator, gentle-mobile-hub, mobile app preview, device_boot, device_act. Operate remote iOS and Android devices via gentle-mobile-hub MCP and open live previews in Gentle Shell GPUI."
license: MIT
metadata:
  author: gentle-mobile-hub
  version: "0.1"
---

## When to Use

Use this skill when building, installing, inspecting, or testing an iOS or Android app on a remote (or local) `gentle-mobile-hub` MCP server from Gentle Shell.

## Hard Rules

- **Never hardcode or print tokens**: use the same `GENTLE_MOBILE_TOKEN` in the server and client environments; configure Gentle Shell with `--bearer-token-env-var GENTLE_MOBILE_TOKEN`; never echo raw Bearer tokens in terminal output, code, or chat replies.
- **Prefer semantic snapshots over blind coordinates**: run `device_act` with `action: "snapshot"` first to inspect the UI tree and element references, then use `press` or `fill` against those targets. Reserve `screenshot` for visual verification.
- **Prefer the package tool for uploads**: when the gentle-mobile-hub package is installed (the `mobile_upload_artifact` tool exists), upload with `mobile_upload_artifact` so the token never appears in a command. The user can also run `/mobile run <app.apk> [<app-simulator.zip>]`, which uploads and asks you to preview. Use curl only as a fallback. The tool only uploads files under the working directory; for other paths ask the user to run `/mobile run`.
- **Upload remote binaries via `/v1/artifacts`**: when `gentle-mobile-hub` runs on another machine (for example a remote Mac over Tailscale), upload an Android `.apk` or a ZIP containing exactly one iOS Simulator `.app` (never a physical-device `.ipa`) to `POST /v1/artifacts` and pass `artifactId` to `device_install`. Use `artifactPath` only for files already on the `gentle-mobile-hub` host.
- **Always shut down devices when finished**: call `device_shutdown` at the end of a test run so simulators and emulators do not stay warm until `GENTLE_MOBILE_IDLE_TTL` expires.

## Standard Workflow

1. **Discover devices**: call `device_list` (optional `platform`: `"android"` or `"ios"`) to get available device IDs, names, and current states.
2. **Boot device & get stream URL**: call `device_boot` with `platform` and `device` (AVD name, emulator serial, simulator UDID, or simulator name). Capture `device.id` and `previewUrl`. The URL grants access to a shared dashboard; never log it or include it in chat.
3. **Open live preview in Gentle Shell GPUI**: if `previewUrl` is returned, open it in Gentle Shell's integrated browser so the developer can watch and interact live:
   ```bash
   gentle-open "<previewUrl>"
   ```
4. **Stage and install the app binary** (skip if already installed):
   - Preferred: call `mobile_upload_artifact` with the local path and use the returned `id`.
   - Fallback without the package: upload the build from the client machine:
     ```bash
     curl -fsS -X POST "$GENTLE_MOBILE_URL/v1/artifacts" \
       -H "Authorization: Bearer $GENTLE_MOBILE_TOKEN" \
       -F "file=@./path/to/app.apk"
     ```
     (Or raw upload with `-H "X-Filename: app.apk" --data-binary @./path/to/app.apk`.)
   - Call `device_install` with `platform`, `deviceId`, and the returned `id` as `artifactId`.
5. **Drive and inspect the UI (`device_act` loop)**:
   - Launch the app: `action: "open"`, `packageId: "<bundle-or-package-id>"`.
   - Inspect elements: `action: "snapshot"`.
   - Interact: `action: "press"` (`target`) or `action: "fill"` (`target`, `text`).
   - Verify visually or debug crashes: `action: "screenshot"` or `action: "logs"`.
6. **Clean up**: call `device_shutdown` with `platform` and `deviceId`. Delete staged artifacts via `DELETE /v1/artifacts/{id}` if no longer needed.

## MCP Tools Reference

| Tool | Required Inputs | Key Outputs |
|---|---|---|
| `device_list` | _(none; optional `platform`)_ | `devices[]` (`id`, `name`, `platform`, `state`, `osVersion`) |
| `device_boot` | `platform`, `device` | `device`, `previewUrl`, `streamPort` |
| `device_install` | `platform`, `deviceId`, (`artifactId` or `artifactPath`) | `installed`, `platform`, `deviceId`, `artifactId` |
| `device_act` | `platform`, `deviceId`, `action` (`snapshot`\|`press`\|`fill`\|`open`\|`screenshot`\|`logs`) | Text output (plus PNG image for `screenshot`) |
| `device_shutdown` | `platform`, `deviceId` | `shutdown`, `platform`, `deviceId` |

## Troubleshooting

- **HTTP 401 on `/mcp` or `/v1/artifacts`**: verify the client's `Authorization: Bearer <token>` header matches `GENTLE_MOBILE_TOKEN` on the host.
- **iOS unsupported error**: iOS Simulators require `gentle-mobile-hub` running on a macOS host with full Xcode (`xcrun simctl`).
- **Missing host tools**: run `gentle-mobile-hub doctor` on the emulator host to verify base tools (`adb` and `emulator` or `xcrun simctl`), preview (`expo-device-hub`, plus `ffmpeg` for Android), and automation (`agent-device`).
