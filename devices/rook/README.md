# Echo Spot (1st gen) — Rook technical notes

To use Encore on the 2017 Echo Spot, follow the
[Android install guide for Rook](../android-generic/README.md#amazon-echo-spot-1st-gen-rook).
The experimental Linux recipe below is not needed to run the Android app.

Rook is a separate MT8163 board from the Echo Dot (2nd gen, Biscuit). This
directory currently owns a **reproducible Linux 6.1 kernel and board-tree
recipe**, not an installable Encore Satellite image. No Rook runtime, installer,
release target, or OTA path is implemented here yet. The unlocked Spot's
diagnostic image has booted to a USB root console; that image includes separate
bench instrumentation and is not an output of this recipe.

## Android APK on Amazon-OSS LineageOS

The primary Android target is the 2017 Echo Spot running
[Amazon-OSS LineageOS 18.1 for Rook](https://github.com/amazon-oss/releases/releases/tag/lineage-18.1-rook-v0.3),
not stock Fire OS or the Linux recipe below. Use the same
[Encore Android APK and install instructions](../android-generic/README.md#install-the-signed-apk)
as other Android displays. Android 11 provides API 30 and the ROM's 32-bit ARM
userspace can use the APK's `armeabi-v7a` libraries. Neither requires a different
SDK target or a Rook-specific APK. The device tree's shipping API 22 describes
the original vendor baseline, not the SDK available to apps on LineageOS.

- **Display:** The [v0.3 device dump](https://github.com/HuskerMinion/techo5-spot/blob/b911d1c0a4494a65a8b0a4eb7e6097dd0fbdb024/docs/dumps/rook-lineage-18.1-bench-unit.txt#L539-L541)
  reports a 480 × 480, 160 dpi display with `FLAG_ROUND`. Encore follows
  Android's `Configuration.isScreenRound`, not the device name or a square
  resolution. Its round layout keeps app-owned content and controls within
  the visible circle, including the viewport for embedded dashboards. The
  content inside a Home Assistant dashboard or an Android system prompt is
  still controlled by Home Assistant or the ROM, respectively.
- **Light:** The [Rook framework overlay at `b27dbfa`](https://github.com/amazon-oss/android_device_amazon_rook/blob/b27dbfaf90155404c16bde2c26b2aefd74abd426/overlays/FrameworksResOverlayRook/res/values/config.xml#L7-L60)
  uses `android.sensor.light` and defines its own lux-to-backlight curve.
  Encore reports the Android HAL's `TYPE_LIGHT` readings as **Illuminance** in
  lux; it does not convert the ROM's backlight levels to lux, set panel
  brightness, or apply a Rook-specific calibration. If Android does not expose
  the sensor, the entity is omitted; stale or invalid readings are unavailable,
  not zero. See [optional illuminance](../android-generic/ADVANCED.md#optional-illuminance).

The maintainer has tried Encore on a Rook. For release testing on the exact ROM
build in use, record `ro.build.version.sdk`, `ro.product.cpu.abilist`, and
`dumpsys display`.
After installing, check that setup, the clock and tap-to-show controls, voice
and timer overlays, settings (including scrolling to the last action), Sendspin
server entry with the keyboard open, and APK review remain usable at the bezel.
Cover and uncover the sensor and check that Home Assistant reports fresh lx
readings in both conditions. Separately enable adaptive brightness in Android
and check the panel response. Test microphone, speaker, and Bluetooth on that
ROM build rather than assuming the display or sensor checks qualify them. A
[v0.3 field report](https://github.com/amazon-oss/releases/issues/31) found that
BLE scanning failed and that the physical mic-off button acted as a power key;
do not rely on that button for microphone privacy on this ROM.

## Kernel baseline

Use the [pinned kernel.org Linux 6.1.194 archive and shared MT8163 series](../../platforms/linux/mt8163/README.md),
AArch64 GCC 14.2.0, Git, Python 3.12+, `make`, `xz`, `gzip`, and `dtc`.
The build refuses a different archive or compiler and requires a new output directory:

```sh
python3 platforms/linux/mt8163/source.py fetch build/kernel-inputs/linux-6.1.194.tar.xz
JOBS=4 sh devices/rook/packaging/build-kernel.sh \
  build/kernel-inputs/linux-6.1.194.tar.xz build/rook/kernel
```

The recipe writes the AArch64 `Image` under `out/`, both Rook EVT/HVT DTBs,
`Image.gz-dtb` with the two DTBs appended in vendor order, and
`effective.config`. It checks every requested fragment option and prints the
kernel and config hashes. It does not assemble an Android boot image, provide
an initramfs, touch a device, or publish the artifacts. The `rdinit=/init`
command line requires a separately supplied initramfs; **do not flash the raw
recipe output as a complete boot image**.

The board tree selects fixed USB peripheral mode, MT6323 VUSB and the matching
USB clock chain. The fragment keeps `MFD_SYSCON` (which selects
`REGMAP_MMIO`) and Inventra DMA enabled; the small MediaTek MUSB patch accepts
reselecting the already configured fixed role during probe, rejects changing
fixed roles, and leaves OTG mode switching alone. The ARM64 Kconfig gates live
in the shared MT8163 series. The EVT and HVT DTBs retain their distinct
volume-key GPIO assignments. This is a minimal USB-rescue kernel: there is no
eMMC, display, audio, Wi-Fi or Bluetooth board port in the recipe.

## What remains separate

Bench-only RAM probes, blink/checkpoint instrumentation and experimental
peripheral candidates live outside the tracked package until a measured board
contract is ready. In particular, this directory does not bundle the USB root
shell used for bring-up. A fresh recipe build and host tests verify source and
configuration, **not** a boot of that recipe image on Rook. Preserve working
recovery and independently verify an assembled boot image before trying it.

Rook needs its own storage/recovery and rootfs design, round display and
Goodix touch, six-channel SPI audio and `i2s_to_spi_6ch_v183.bin` firmware,
Broadcom Wi-Fi on the second USB host, UART Bluetooth, and measured physical
microphone privacy. Biscuit's A/B boot layout, nine-channel audio, LED ring,
and MediaTek WMT/STP radio path are not Rook implementations. Reusable Linux
host and Incubator behavior belong to `platforms/linux`, `core`, and `backends`;
Rook wiring and qualification belong here as each feature is implemented.
