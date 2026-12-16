# Changelog

## 0.2.0 (unreleased)

- Gentle Shell / Pi package: install with `gentle-shell -- install git:github.com/JunDavd/gentle-mobile-hub`. It ships the `gentle-mobile-hub` and `expo-session` skills and the `/mobile` extension.
- `/mobile setup`, `/mobile status` and `/mobile run`: save the hub URL, check health, Tailscale and authentication, and upload builds that the agent then boots and previews on iOS and Android.
- `mobile_upload_artifact` tool: the agent stages builds without handling the token.
- The MCP server registers automatically when `GENTLE_MOBILE_TOKEN` is set. The token is never stored.
- Server installers: `install.sh` (macOS/Linux) and `install.ps1` (Windows) verify `SHA256SUMS` before installing; Homebrew formula `JunDavd/tap/gentle-mobile-hub`.
- Release workflow and `make release-assets` for macOS arm64/amd64, Linux amd64/arm64 and Windows amd64.
