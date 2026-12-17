# Running the hub on an EC2 Mac

An EC2 Mac is a physical Mac mini that AWS reserves for you as a **Dedicated Host**. It is the way to run iOS Simulators without owning a Mac. Lightsail does not offer macOS.

## What it costs

- You pay for the **host allocation**, per second, with a **24-hour minimum** (Apple's macOS license terms).
- **Stopping the instance does not stop billing.** Billing stops only when you **release the host**, which AWS allows once 24 hours have passed.
- After you terminate the instance, AWS scrubs the Mac before the host is available again. That time is billed too.
- Allocating a new host later starts a new 24-hour minimum.

Example in `us-east-2`: `mac2-m2.metal` (M2, 8 vCPU, 24 GiB) costs about USD 0.88/hour, so one session costs about USD 21. A forgotten host costs about USD 630/month. Add EBS storage, AMI snapshots and data transfer out (the live preview streams video). Check current prices for your region, and set an AWS Budget alert before allocating.

Pick an Apple Silicon type (`mac2*`, `mac-m4*`): the Android emulator needs an ARM64 host. 16 GiB is tight for Xcode, an iOS Simulator and an Android emulator at once; 24 GiB is comfortable.

## Before the session (no host billed yet)

1. Request the Dedicated Host quota for your instance type in Service Quotas (for example *Running Dedicated mac2-m2 Hosts* = 1). New accounts start at 0. Approval can take hours or days.
2. Download Xcode's `.xip` from developer.apple.com with your Apple ID, from any computer. Upload it to an S3 bucket in the same region, and note its SHA-256. This keeps the multi-GB download off the billed host.
3. Create a Tailscale auth key (reusable off, ephemeral off, expiring soon) for the Mac.
4. Generate the hub token in your password manager. You will load the same value as `GENTLE_MOBILE_TOKEN` on the Mac and on your machine.

## During the session

1. Allocate one host in the region and launch the latest arm64 macOS AMI on it (`amzn-ec2-macos-*-arm64`). Use an instance profile with `AmazonSSMManagedInstanceCore` and an EBS root volume of at least 200 GiB. Open no inbound ports: you connect through SSM and Tailscale.
2. Wait until the instance is reachable in **Systems Manager → Session Manager** (macOS boot takes several minutes), then start a session and switch to `ec2-user`.
3. Copy `scripts/provision-macos.sh` to the Mac and run it:

   Presign the `.xip` with a long expiry, for example `aws s3 presign s3://<bucket>/Xcode.xip --expires-in 21600` (6 hours), so a re-run can still resume it. Paste the URL and the Tailscale key with `read -rs`, which keeps them out of the screen and the shell history:

   ```bash
   read -rs XCODE_XIP_URL && export XCODE_XIP_URL
   export XCODE_XIP_SHA256='<sha256>'
   read -rs TS_AUTHKEY && export TS_AUTHKEY      # or skip it and run `sudo tailscale up` interactively
   bash provision-macos.sh
   ```

   Preview the plan first with `PROVISION_DRY_RUN=1 bash provision-macos.sh`. Xcode downloads first and resumes on a re-run. The script is idempotent, so re-run it after fixing a failed step. Expect about an hour, most of it for Xcode and the iOS runtime.
4. Open a new login shell (`exec zsh -l`) so `PATH` picks up `~/.local/bin` and the Android SDK that the script added to `~/.zprofile`. Load `GENTLE_MOBILE_TOKEN` (`read -rs GENTLE_MOBILE_TOKEN && export GENTLE_MOBILE_TOKEN`) and run the `gentle-mobile-hub serve ...` command the summary prints. It binds to the Mac's Tailscale address, so a security-group mistake cannot expose the hub. If Tailscale is not up yet, the summary says so instead: run `sudo tailscale up`, then re-run the script.
5. On your machine, with the same token exported: `/mobile setup http://<mac>.<tailnet>.ts.net:8787`, then `/mobile status`, then `/mobile run app.apk app-simulator.zip`.

## After the session

1. Clear the shell history (`rm -f ~/.zsh_history ~/.bash_history ~/.cache/gmh-xcode/Xcode.xip`) and log the Mac out of Tailscale (`sudo tailscale logout`). Then create an AMI from the instance, so the next session starts with everything installed. Deregister the AMI when you no longer need it, because snapshots are billed monthly.
2. Terminate the instance.
3. **Release the Dedicated Host**: `aws ec2 release-hosts --host-ids <host-id> --region us-east-2`. Confirm with `aws ec2 describe-hosts --region us-east-2` that no host is still allocated.
4. Delete the Xcode `.xip` from S3 if you will not reuse it, and revoke the Tailscale auth key.
