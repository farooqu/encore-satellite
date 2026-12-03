# Rook BCM43569A2 bench connectivity

This opt-in Linux 6.1 build is for offline assembly and later hardware
qualification. It is not an installable Encore package. The default build is
still the USB-rescue baseline; neither build embeds or downloads firmware.

```sh
JOBS=4 sh devices/rook/packaging/build-kernel.sh --connectivity \
  /path/to/libreecho-source.tar.gz build/rook/radios
python3 -B devices/rook/packaging/connectivity/test_radios.py build/rook/radios
```

The offline test takes actual build output. It checks both DTBs and the
effective config, privately stages synthetic firmware and factory-address
fixtures, and tests Wi-Fi setup with mocked `ip` and `wpa_supplicant`. It
does not exercise USB enumeration, load real firmware, or join a network.

## Evidence and port decisions

- [Amazon Rook 4.9 at `4174e0b4d0e2`](https://github.com/amazon-oss/android_kernel_amazon_mt8163/tree/4174e0b4d0e2eb452d14fbe3c0e5094611f748b6):
  `arch/arm64/boot/dts/mediatek/{rook.dtsi,mt8163.dtsi}` enable MUSBFSH
  (`usb1` at `0x11270000`, SPI 73), assign active-high WL_REG_ON to GPIO 27,
  name GPIO 29 as WLAN host-wake, and wire Bluetooth shutdown to GPIO 28
  and UART1 (`0x11003000`, SPI 92, RX/TX 81/82). The MT8163 Linux pinmux
  identifies GPIO 51/52 as UART1 CTS/RTS; the mux and flow control on the
  new image are not confirmed by a bench test.
- Vendor `drivers/misc/mediatek/usb11/mt8163/` provides the SIF + `0x900`
  PHY bank, fixed host recovery sequence, W1C IRQs, hardware toggle update,
  clocks and endpoint layout. The 6.1 port reuses the MediaTek MUSB core for
  that bank. USB11 starts in PIO; the rescue USB0 keeps its existing gadget
  role and Inventra DMA. The controllers have distinct PHY/transceiver
  state. WL_REG_ON is a radio enable, not a 5 V VBUS control. GPIO 29 is
  not used: this port does not configure host-wake/wake-on-WLAN or qualify
  system suspend and resume.
- [Techo5 Spot at `b911d1c0a449`](https://github.com/HuskerMinion/techo5-spot/blob/b911d1c0a4494a65a8b0a4eb7e6097dd0fbdb024/docs/hardware.md)
  reports `0a5c:bd27` on its second USB bus and an association at 5 GHz
  with the 4.9 `amzn-bcmdhd` module. It reports Bluetooth H4 on `/dev/ttyMT1`
  at 115200 from ROM, BCM43569A2 patchram, then 3 Mbit/s with RTS/CTS and the
  unit's factory address. Those are Techo5 observations on a different
  kernel, not results from this Encore recipe.
- The pinned 6.1 `brcmfmac/usb.c` already matches `0a5c:bd27` and asks for
  `brcm/brcmfmac43569.bin` (one USB TRX, not a separate NVRAM request).
  [Amazon `amzn-bcmdhd` at `937ab17580dd`](https://github.com/amazon-oss/android_kernel_amazon_amzn-bcmdhd/tree/937ab17580dd7fc19b6f76d14e05f70e8b2d0f91)
  `bcmdhd/{dbus.c,bcmutils.c,include/trxhdr.h}` documents how the vendor packs
  board NVRAM with the USB image. For Bluetooth, serdev owns UART1 and its
  shutdown GPIO; the Broadcom driver requests only the explicit Rook HCD,
  changes the baud rate after applying it, and sets the DTB's factory BD_ADDR.
  Do not run an additional attach daemon or apply Biscuit's WMT/STP setup.

## Stage explicitly reviewed local inputs

For private bench use only, provide approved SHA-256 values and local copies
of the Rook `bcm43569a2-firmware.bin`, `bcm43569a2.nvm`, and the matching
Bluetooth HCD (Techo5 used `BCM43569A2_001.003.004.0142.0191.hcd`). Also
provide private copies of the unit's `mac_addr` and `bt_mac_addr` IDME values
in twelve-hex-digit form. The stager neither reads a device nor approves
redistribution; decide provenance and use rights separately. No default URLs,
firmware fallback, release action, or device write is provided.

```sh
python3 -B devices/rook/packaging/connectivity/stage-radios.py \
  build/rook/radios /path/to/new-private-stage \
  --wifi-trx "$APPROVED_WIFI_SHA256" /private/bcm43569a2-firmware.bin \
  --wifi-nvram "$APPROVED_NVRAM_SHA256" /private/bcm43569a2.nvm \
  --bt-hcd "$APPROVED_BT_SHA256" /private/BCM43569A2_001.003.004.0142.0191.hcd \
  --wifi-address /private/mac_addr --bt-address /private/bt_mac_addr
```

The stager only accepts uncompressed TRX v1 with separate text NVRAM and
an HCD made of Write_RAM records and a final Launch_RAM. Stop and inspect if
a reviewed file has a different format; the real inputs have not been tested
with this stager. It creates a private initramfs file tree and reappends the
EVT/HVT DTBs in order, enabling Bluetooth only in the personalized DTBs.
Never commit or publish those DTBs, the staged payload, the firmware, the
IDME values, or the Wi-Fi credentials. Use the staged firmware in the initial
ramdisk; the drivers are built in and can request it before a later root
mount. This does not provide `/init`, an Android boot image, or a flash path.

On an independently prepared bench image, check USB rescue and Wi-Fi
enumeration together before attempting association. Once the `brcmfmac`
interface exists, run `sh start-wifi.sh INTERFACE PRIVATE_WPA_CONF
/etc/rook/wifi-address` in the initramfs with `ip` and `wpa_supplicant`
installed. It sets the factory address on the down interface before handing
off to `nl80211`; run the image's DHCP client after association. For Bluetooth,
use BlueZ on the HCI device registered by serdev. Confirm the patch load, HCI
version, correct local address and LE/BR-EDR operation, then retest both radios
and USB ACM across cold boots on the applicable board revision. None of those
checks has been performed on an Encore Rook connectivity image.
