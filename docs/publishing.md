# Publishing to Gentle Hub

Gentle Hub (https://gentlemanprogramming.com/gentle-hub/) discovers public GitHub repositories by topic. Discovery is eventual; no schedule is promised.

## Before the first listing

1. Validate end to end on a real macOS host: run the installer, `gentle-mobile-hub doctor`, `/mobile setup`, `/mobile status` and `/mobile run` with one iOS Simulator `.app` ZIP and one `.apk`.
2. Create the tap repository `JunDavd/homebrew-tap` (public, with a `Formula/` directory) and add a fine-grained token with contents write access to it as the `HOMEBREW_TAP_TOKEN` secret of this repository. Without the secret, the release still attaches `gentle-mobile-hub.rb` but does not update the tap.
3. Merge the release branch into `main`, update `CHANGELOG.md` and the `version` in `package.json`, then tag:

   ```bash
   git tag v0.2.0
   git push origin v0.2.0
   ```

4. Check the release assets: five binaries, `SHA256SUMS`, `install.sh`, `install.ps1` and `gentle-mobile-hub.rb`.
5. Install the package in a clean Gentle Shell home: `gentle-shell --home "$(mktemp -d)" -- install git:github.com/JunDavd/gentle-mobile-hub@v0.2.0`.

## List the repository

Add the topics to the repository:

```bash
gh repo edit JunDavd/gentle-mobile-hub --add-topic gentle-shell-package --add-topic gentle-shell-extension
```

`gentle-shell-package` makes the repository a Shell resource; `gentle-shell-extension` sets its subtype. Without a subtype it is listed as Resource.
