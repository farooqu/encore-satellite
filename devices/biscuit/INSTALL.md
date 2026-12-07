# Install Encore on Amazon Echo Dot (2nd gen)

Use this guide for the second-generation Echo Dot, also called **Biscuit**.

**A clean install erases the Dot's internal storage, Wi-Fi settings, and
Home Assistant pairing without a backup.** The installer changes how the Dot
boots and leaves TWRP and the two Fire OS system partitions in place. If your
Dot runs Encore, [check for an update](#update-an-existing-install) first.

## Before you start

- Set up [Home Assistant, Voice Incubator, and a trusted local network](../../README.md#before-you-start).
  The Dot needs **WPA2-Personal Wi-Fi** and its password.
- Use an **unlocked Dot with working Biscuit TWRP recovery**. Make sure you can
  get back into recovery before you install. Follow the
  [Biscuit unlock and recovery guide](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/)
  if the Dot isn't ready. Encore does not unlock the Dot or install TWRP.
- Keep the [original Wi-Fi and Bluetooth files](packaging/README.md#stock-radio-firmware)
  in both Fire OS system slots. The oldest software version we checked with
  a match is `9698492804` (Fire OS 6.5.6.1). Use the numeric version as a guide.
  The installer checks the files in both slots.
- Use a Linux or macOS computer, a USB data cable, and enough free disk space
  to download the release. Install [Android platform-tools](https://developer.android.com/tools/releases/platform-tools)
  (`adb`), Git, [GitHub CLI](https://cli.github.com/) (`gh`), Python 3.12 or
  later, and OpenSSL with Ed25519 support. Sign in with `gh auth login`.
- Back up anything you want to keep. Use the [manual install guide](MANUAL-INSTALL.md)
  if you need boot backups or have a separate signed install bundle.

## One-command clean install from recovery

1. Open [Encore releases](https://github.com/farooqu/encore-satellite/releases).
   Look for a tag starting `biscuit-v`. Choose a signed
   [Stable release](../../README.md#release-channels) when available. Copy the
   full tag. Without `--version`, the installer can select a newer Dev build.
2. In a terminal, clone the full Encore repository. A source ZIP or a shallow
   clone lacks the Git history the installer checks.

   ```sh copy Copy Encore Checkout Commands
   git clone https://github.com/farooqu/encore-satellite.git
   cd encore-satellite
   ```

3. Boot the Dot into **TWRP**, not fastboot. Connect it by USB and disconnect
   other USB devices that use `adb`. Replace `biscuit-vX.Y.Z` below with the
   tag you copied. Run these commands in the same terminal:

   ```sh copy Copy Biscuit Preflight Commands
   BISCUIT_TAG='biscuit-vX.Y.Z'
   python3 devices/biscuit/packaging/clean_install.py --version "$BISCUIT_TAG"
   ```

   The installer checks the release and the Dot's radio files without writing
   to the device. Wait for **Read-only signed native preflight passed** before
   continuing. To verify which TWRP you have, add `--twrp-sha256` to both commands
   with a trusted SHA-256 of the full installed recovery partition. Don't use
   the hash of the shorter TWRP image file.
4. **The next command erases the Dot's saved setup and internal storage.** With
   the Dot still in TWRP, run:

   ```sh copy Copy Biscuit Install Command
   python3 devices/biscuit/packaging/clean_install.py --version "$BISCUIT_TAG" --apply
   ```

   Don't disconnect the Dot or cut power during installation. The installer
   checks its writes and requests a reboot. Wait for Encore to start. If the
   installer stops with an error, stay in TWRP. Check the error before retrying.

## Set up Wi-Fi, Home Assistant, and voice

1. **Join Wi-Fi.** Press the Dot's **Action** button. Use Home Assistant's Improv
   discovery or an [Improv-compatible Bluetooth client](https://www.improv-wifi.com/)
   on a nearby Bluetooth-capable device. Choose your WPA2-Personal network and
   enter its password.
2. **Add the Dot to Home Assistant.** Once the Dot is online, press **Action**
   again. Within two minutes, go to **Settings → Devices & services** in Home
   Assistant and add **Encore Echo Dot**. If it isn't listed, add **ESPHome**
   manually with the Dot's IP address and port `6053`. If time runs out, press
   **Action** again. No encryption key entry is needed.
3. **Connect voice separately.** Add the Dot in Voice Incubator by discovery,
   or enter the Dot's IP address and port `6055`. Assign a wake word to the Dot
   in Voice Incubator. Unmute the Dot, then say the wake word and try a short
   command such as “Set a timer for one minute.”

If the wake word doesn't work, check that the Dot is connected in Voice
Incubator, has a wake word assigned, and isn't muted.

## Optional: music and Bluetooth

On the Dot's ESPHome device page in Home Assistant, use **Sendspin music**
and **Bluetooth proxy** to turn those features on or off. You don't need
either switch for voice. See [how to play music with Music Assistant](../../docs/sendspin-targets.md).

## Update an existing install

If Home Assistant offers a compatible **Firmware update** for the Dot, use
that instead of a clean install. It keeps your Wi-Fi and Home Assistant pairing.
If no update is offered, check the release notes before reinstalling. Not every
release can update every installed version in place.

See the [manual guide](MANUAL-INSTALL.md) for recovery steps.
