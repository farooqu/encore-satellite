# Encore's MT8163 Linux base

`source.json` pins the kernel.org Linux 6.1.194 archive and its stable Git
revision. `source.py` verifies the archive and applies `patches/` in filename
order, then the consumer's board patches. Patch failures stop the build. Neither
current board recipe fetches LibreEcho-Linux. Rebuilds of pre-migration release
commits still use the original pins from those commits.

The shared series retains MT8163 clock/reset bindings, clocks, pinctrl, SCPSYS,
PMIC wrapper, the SoC DTSI and MUSB. Upstream now handles the procfs no-mm
case; the series retains the source check but no longer patches that code. Patch headers record
the historical origin of these imports from LibreEcho-Linux `5bc811d3c` and
Encore's ARM64 enablement. Keep original authorship, notices and SPDX headers
when refreshing the patches. Shared here means required by the current board
recipes, not that another MT8163 board can use their firmware or wiring.

* [Rook](../../../devices/rook/README.md) adds fixed-role MUSB, a rescue config,
  and separate EVT/HVT DTBs. It is not an installable Encore release.
* [Biscuit](../../../devices/biscuit/packaging/README.md#build-locally) adds its
  board/peripheral and vendor connectivity support, Encore driver fixes, and the
  native A/B recipe. The audio FPGA comes from Amazon's pinned source archive;
  Wi-Fi/Bluetooth firmware stays on the owner's Dot. The two historical
  README/CI files in its contract-fixture patch are test inputs inside the
  extracted kernel tree, not active Encore workflows.

The source migration preserves the Biscuit kernel and DTB bytes exercised on
the clean-install bench build (including Wi-Fi enrollment, Home Assistant
pairing, and native Voice Incubator before and after reboot). The Rook kernel
and both rescue DTBs also match the old recipe's bytes, but Rook still needs a
board boot check. Neither result qualifies a newer stable point release.

Unmodified 6.1.178 and 6.18.66 can produce a generic AArch64 `Image`, but
their configs lose MT8163 clocks, pinctrl and power domains and Biscuit's
connectivity, privacy and audio drivers. Source checks of 6.6.163 and 6.12.120
also found no replacement for the MT8163 clock or pinctrl drivers. Generic
MMC, I²C, SPI and MUSB support already exists upstream; it is not a substitute
for the missing SoC and board support. A test replay onto 6.1.193 hit Biscuit
conflicts in the Bluetooth HCI header and TLV320 codec; resolve and qualify
those separately rather than rolling a stable update into the source migration.
The 6.1.194 update rebases those changes and the early LE SMP registration.
The Biscuit RAM-only bench boot verified USB enumeration, eMMC discovery and
over six minutes of Linux uptime. That does not qualify a full Encore image or
Rook hardware.

For a stable update, change the archive and commit pins together, update
Biscuit's release input lock, then apply the series without dropping a failing
patch until its replacement is verified. Build both CI jobs, inspect effective
configs and DTBs, and compare the resulting kernel and source-kit manifests.
When bytes change, qualify Biscuit clean install, OTA/rollback, radio and audio
on a test Dot, and qualify the assembled rescue image separately on each Rook
revision.
