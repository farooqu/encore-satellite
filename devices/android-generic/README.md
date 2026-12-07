# Install Encore on an Android display

Use the Android Tablet app for voice on a Meta Portal, an Echo Spot running
LineageOS, or a compatible tablet. You can show a Home Assistant dashboard
on the same screen.

## Before you start

- Set up [Home Assistant, Voice Incubator, and a trusted local network](../../README.md#before-you-start).
- Use an Android 8 or newer device that runs ARM64 or 32-bit ARM apps. Check
  that its microphone and speaker work and that it allows installs outside
  the app store. Encore doesn't provide an x86 APK.
- For USB installs, use a data cable and a computer with
  [Android platform-tools](https://developer.android.com/tools/releases/platform-tools).
  Turn on USB debugging and approve the computer on the display. You don't
  need root or Android device-owner enrollment.

### Meta Portal (2nd gen, 10-inch)

Use USB for the first install. On the Portal, open **Settings → Debug → ADB
Enabled**. Connect a USB-C data cable and approve the computer. See
[Meta's ADB setup guide](https://developers.meta.com/vr/documentation/android-apps/portal-setup/)
for help finding the setting.

After setup, [start updates from Home Assistant](#update-a-meta-portal) and
approve them on the Portal. You don't need USB for that update process.

### Amazon Echo Spot (1st gen, Rook)

You need the 2017 Echo Spot already running
[Amazon-OSS LineageOS 18.1 for Rook](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-rook-v0.3)
(Android 11). Follow the tablet install steps below once LineageOS is running.
**Use Encore's on-screen mic control for privacy.** A [report for this ROM](https://github.com/amazon-oss/releases/issues/31)
says the physical mic-off button acts as the power button and Bluetooth Low
Energy scans fail.

### Samsung Galaxy Tab A7 Lite

Encore opened to **Pair with Home Assistant** on the Wi-Fi model (SM-T220)
running LineageOS 21 GSI (Android 14).

## Install the signed APK

1. Open [Encore releases](https://github.com/farooqu/encore-satellite/releases).
   Look for a tag starting `android-tablet-v`. Choose [Stable](../../README.md#release-channels)
   when available. Under **Assets**, download `encore-android.apk`.
2. Check that the file's SHA-256 matches the digest GitHub shows for that
   asset. On macOS run `shasum -a 256 encore-android.apk`; on Linux run
   `sha256sum encore-android.apk`; in Windows PowerShell run
   `Get-FileHash encore-android.apk`. If the values differ, don't install it.
3. On a Portal, follow the [USB steps below](#install-from-a-computer-over-usb).
   On other displays, open the APK and approve Android's install prompt. If Android
   asks you to allow installs from the app opening the file, turn that permission
   off again after installing.

### Install from a computer over USB

Disconnect any other Android devices. With the APK in your current directory,
run `adb devices` and check that your display is listed as `device`, not
`unauthorized`. Then run:

```sh copy Copy Android Install Command
adb -d install encore-android.apk
```

Wait for `Success`, then open Encore on the display. Turn off USB debugging when
you no longer need it.

## Set up the app

1. **Allow the microphone.** Open Encore and grant microphone access when asked.
   You can skip the notification prompt.
2. **Add Encore to Home Assistant.** Tap **Pair with Home Assistant**. Within
   two minutes, open **Settings → Devices & services** in Home Assistant and
   add the discovered **Encore Display**. If it isn't listed, add **ESPHome**
   manually with the display's IP address and port `6053`. If time runs out,
   tap **Pair with Home Assistant** again. No encryption key entry is needed.
3. **Connect voice separately.** In Voice Incubator, add the discovered Encore
   device. If it isn't listed, enter the display's IP address and port `6055`.
   Assign a wake word to the display in Voice Incubator. Make sure the mic
   isn't muted in Encore, then say the wake word and try a short command such
   as “Set a timer for one minute.”
4. **Finish setup.** Tap **Continue setup**. Music, Bluetooth proxy, and
   dashboards are optional. Tap **Done** when you're ready.
   **Settings → Device setup** reopens the checklist.

- **Missing Home Assistant controls:** Reload the ESPHome integration for the display.
- **Wake word not working:** Check the assigned wake word and connection in
  Voice Incubator. On the display, check microphone permission and turn on the mic.

After restarting your display, open Encore again. A normal install doesn't
start the app in the background.

## Optional: music, Bluetooth, and light readings

Use **Sendspin music** on the display's ESPHome device page to turn the
[music player](../../docs/sendspin-targets.md) on or off. In Encore, open
**Settings → Bluetooth proxy** to set up or turn off Bluetooth scanning.
If Android exposes a light sensor, Home Assistant shows **Illuminance**.

## Optional: use Encore as your Home screen

In Encore, open the gear menu, choose **Make Encore Home**, and confirm in
Android. If Android doesn't ask, choose **Encore Satellite** in its Home app
picker. The Home button or gesture now returns to Encore. You can still
use **Open system settings** in Encore. Before switching on a Meta Portal,
check that you can get back to the original Home screen.
See [how to switch back](ADVANCED.md#use-encore-as-the-android-home-screen).

## Optional: show a Home Assistant dashboard

Open **Settings → Dashboards**, enter your Home Assistant address, then tap
**Choose dashboards**. Sign in and select the views you want. Swipe left or
right to switch between the clock and dashboards. Use HTTPS and a non-admin
Home Assistant account for the display.

## Update without losing your setup

On Meta Portal, use the [Portal update steps](#update-a-meta-portal).

Open **Settings → Firmware updates**. If Encore offers an update, choose
**Install update** and confirm on the display if Android asks. To update over
USB, download a newer signed Android Tablet APK and run
`adb -d install -r encore-android.apk`.
**Don't uninstall Encore or clear its data** if an update fails. Both erase
your saved settings and pairing.

### Update a Meta Portal

1. In Home Assistant, open the Portal's ESPHome device. Under **Firmware update**,
   choose **Install**. Encore downloads and verifies the update.
2. Wait for **APK update status** to say the download is ready. On the Portal,
   open Encore's **Satellite settings → Firmware updates → Review downloaded
   update**. Choose **Continue to installer** and confirm in Android. If Encore
   asks you to allow APK installation, grant that permission and open
   **Review downloaded update** again.
3. Open Encore after installing to reconnect and use voice again.

If Android keeps refusing the update, use the USB update command above.
Don't uninstall Encore or clear its data.

For more, see [advanced setup and development](ADVANCED.md).
