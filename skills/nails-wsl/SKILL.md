---
name: nails-wsl
description: "Trigger: start or stop a Nails development session, Metro, Android Fast Refresh or live Nails preview in GPUI from WSL."
license: MIT
metadata:
  author: gentle-mobile-hub
  version: "0.1"
---

## Activation Contract

Use for the local Nails Android development session in Ubuntu WSL, not a remote build or an iOS session.

## Hard Rules

- Only start in the trusted Nails repository. Never send project files or executable commands to the MCP server.
- Keep the authenticated preview URL out of logs and chat. Do not replace an active emulator or Metro instance.
- Do not edit source files, sign in or change user data just to start the session.

## Decision Gates

- For a live session, leave it running until the developer asks to stop.
- For a bounded test, stop only the session you started, including on test failure.

## Execution Steps

1. From the Nails root, run `~/limrun-hub/dist/nails-wsl start` in the background. Observe `Ready:` before claiming the preview opened. Use a line-event monitor if available; do not wait for the long-running process to exit before working.
2. Use the printed serial for `device_act` with `platform: android` and `action: snapshot`. An unchanged snapshot is not a missing screen. Use `screenshot` if necessary.
3. For cleanup run `~/limrun-hub/dist/nails-wsl stop`. Wait for the original start process to exit and verify `test_login` is shut down via `device_list`.

## Output Contract

Report readiness, the observed screen and whether the session is active or stopped. Report any failed cleanup explicitly.

## References

[Local prerequisites and usage](../../README.md#nails-development-on-wsl)
