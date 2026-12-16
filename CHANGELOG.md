# Changelog

## Unreleased

- The extension refuses plain `http://` hub URLs that would send the token in clear text. `https://`, loopback, the WSL gateway (NAT mode only) and Tailscale addresses (`*.ts.net`, `100.64.0.0/10`) are accepted.
- `mobile_upload_artifact` only uploads files under the working directory, can be cancelled, and sends ASCII-safe file names.
- `/mobile run` reports builds already staged when a later upload fails. If the agent starts a turn while builds upload, the preview request is queued as a follow-up.
- Clearer errors: a host that answers but is not a hub is no longer reported as unreachable. A missing artifact id is rejected, and errors saving the setup are reported.

## 0.2.0 (unreleased)

- Gentle Shell / Pi package: install with `gentle-shell -- install git:github.com/JunDavd/gentle-mobile-hub`. It ships the `gentle-mobile-hub` and `expo-session` skills and the `/mobile` extension.
- `/mobile setup`, `/mobile status` and `/mobile run`: save the hub URL, check health, Tailscale and authentication, and upload builds that the agent then boots and previews on iOS and Android.
- `mobile_upload_artifact` tool: the agent stages builds without handling the token.
- The MCP server registers automatically when `GENTLE_MOBILE_TOKEN` is set. The token is never stored.
- Server installers: `install.sh` (macOS/Linux) and `install.ps1` (Windows) verify `SHA256SUMS` before installing; Homebrew formula `JunDavd/tap/gentle-mobile-hub`.
- Release workflow and `make release-assets` for macOS arm64/amd64, Linux amd64/arm64 and Windows amd64.
