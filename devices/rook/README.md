# Echo Spot (1st gen) — Rook development package

Rook is a separate MT8163 board from the Echo Dot (2nd gen, Biscuit). This
directory currently owns a **reproducible Linux 6.1 kernel and board-tree
recipe**, not an installable Encore Satellite image. No Rook runtime, installer,
release target, or OTA path is implemented here yet. The unlocked Spot's
diagnostic image has booted to a USB root console; that image includes separate
bench instrumentation and is not an output of this recipe.

## Kernel baseline

Use the LibreEcho-Linux source archive at
[`5bc811d3cd7091e8d70f9faa0bc12c5cf4e77ae0`](https://github.com/aslater3/LibreEcho-Linux/tree/5bc811d3cd7091e8d70f9faa0bc12c5cf4e77ae0)
(SHA-256 `f58e578ff17b3b3d216416f8aa5f0e5308413f13a0d5c784cdef5b0ec32be2d6`),
AArch64 GCC 14.2.0, `make`, `patch`, `gzip`, and `dtc`. The build refuses a
different archive or compiler and requires a new output directory:

```sh
JOBS=4 sh devices/rook/packaging/build-kernel.sh \
  /path/to/libreecho-source.tar.gz build/rook/kernel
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
fixed roles, and leaves OTG mode switching alone. The three ARM64 Kconfig gates
are separate from this USB fix. The EVT and HVT DTBs retain their distinct
volume-key GPIO assignments. This is a minimal USB-rescue kernel: there is no
eMMC, display, audio, Wi-Fi or Bluetooth in the default build. For a separate,
opt-in build and private firmware staging, see [bench connectivity](packaging/connectivity/README.md).

## What remains separate

Bench-only RAM probes, blink/checkpoint instrumentation and experimental
peripheral candidates live outside the tracked package until a measured board
contract is ready. In particular, this directory does not bundle the USB root
shell used for bring-up. A fresh recipe build and host tests verify source and
configuration, **not** a boot of that recipe image on Rook. Preserve working
recovery and independently verify an assembled boot image before trying it.

Rook needs its own storage/recovery and rootfs design, round display and
Goodix touch, six-channel SPI audio and `i2s_to_spi_6ch_v183.bin` firmware,
radio qualification on hardware, and measured physical microphone privacy.
Biscuit's A/B boot layout, nine-channel audio, LED ring,
and MediaTek WMT/STP radio path are not Rook implementations. Reusable Linux
host and Incubator behavior belong to `platforms/linux`, `core`, and `backends`;
Rook wiring and qualification belong here as each feature is implemented.
