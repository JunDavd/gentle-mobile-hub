---
name: expo-session
description: "Trigger: open or stop an Expo Android dev client, Metro, Fast Refresh or a live app preview in Gentle Shell GPUI from WSL."
license: MIT
metadata:
  author: gentle-mobile-hub
  version: "1.0"
---

## Activation Contract

Use for a trusted Expo app in WSL with a compatible Android development build already installed on a dedicated Windows AVD. This is not Expo Go, an APK builder or an iOS session.

## Hard Rules

- Local Expo config executes project code. Use only a trusted checkout. Never print tokens, preview URLs or raw project config.
- Do not edit the app, install packages, sign in or stop other users' processes to start a preview.
- Never send project files or executable commands to MCP. Do not modify user data or replace an active Metro server.
- Do not take over an existing emulator. One session per WSL user.

## Decision Gates

- Start from the current workspace. If multiple apps or stopped AVDs match, ask the developer to select one unless already specified. Use `--device NAME` for an AVD. For multiple apps with a shared Expo CLI, use `--workspace . --project apps/mobile` only from a trusted root. The app directory must be relative to and inside that workspace. With `--project DIR` alone, the CLI must be inside DIR.
- Use `--scheme` and `--package` only for known dev build overrides; normally use auto-detection. Use `--port` only when requested.

## Execution Steps

1. Run `~/.local/bin/expo-session start` in the background. Observe `Ready:` via a line-event monitor or redirected log. Keep the process alive for the development session.
2. Use `device_act` with the reported Android serial and `snapshot` to confirm the rendered app. The dev client may connect before rendering. An unchanged snapshot is not a missing screen. Use `screenshot` when needed.
3. Leave interactive sessions running until asked to stop. For bounded tests stop only the session you started, including on failure. Run `~/.local/bin/expo-session stop`, check the original process exit and confirm shutdown with `device_list`.

## Output Contract

Report the selected app, AVD, Metro port, UI evidence and whether the session remains active. Report cleanup errors explicitly.
