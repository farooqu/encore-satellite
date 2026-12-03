#!/usr/bin/env python3
"""Offline Rook radio build and userspace contract (uses dummy blobs only)."""

import argparse
import hashlib
import os
from pathlib import Path
import struct
import subprocess
import tempfile
import zlib


RECIPE = Path(__file__).resolve().parent
BT = "/soc/serial@11003000/bluetooth"
USB0 = "/soc/usb@11200000"
USB1 = "/soc/usb@11270000"


def get(dtb, node, prop, kind="s"):
    return subprocess.check_output(["fdtget", "-t", kind, dtb, node, prop], text=True).strip()


def check_dtb(dtb, revision):
    assert get(dtb, "/", "version") == revision
    assert get(dtb, "/chosen", "stdout-path") == "serial0:921600n8"
    expected = "32 1" if revision == "evt" else "25 1"
    assert get(dtb, "/keys/volume-up", "gpios", "x").split(" ", 1)[1] == expected
    assert get(dtb, USB0, "dr_mode") == "peripheral"
    assert get(dtb, USB0, "reg", "x") == "0 11200000 0 10000 0 11210000 0 900"
    assert get(dtb, USB1, "dr_mode") == "host"
    assert get(dtb, USB1, "reg", "x") == "0 11270000 0 10000 0 11210900 0 100"
    assert get(dtb, USB1, "interrupts", "u") == "0 73 8"
    assert get(dtb, USB0, "usb-phy", "x") != get(dtb, USB1, "usb-phy", "x")
    assert get(dtb, USB1, "host-power-supply", "x") == get(dtb, "/regulator-wl-reg-on", "phandle", "x")
    assert get(dtb, "/regulator-wl-reg-on", "gpio", "u").split(" ", 1)[1] == "27 0"
    assert get(dtb, BT, "status") == "disabled"
    assert get(dtb, BT, "shutdown-gpios", "u").split(" ", 1)[1] == "28 0"
    assert get(dtb, BT, "max-speed", "u") == "3000000"
    assert get(dtb, "/soc/pinctrl@1000b000/uart1-pins/pins", "pinmux", "x") == "5101 5201 3301 3401"


def run_stager(build, directory):
    def input_file(name, data):
        path = directory / name
        path.write_bytes(data)
        return str(path)

    # Build a minimal v1 header with deliberately unequal payload/entry values.
    code = b"fake firmware"
    fields = struct.pack("<IIII", 0x10020, len(code), 0x1020304, 0)
    crc = zlib.crc32(fields + code) ^ 0xFFFFFFFF
    trx = b"HDR0" + struct.pack("<II", 28 + len(code), crc) + fields + code
    nvram = b"# test fixture\r\na=12\r\nb=3 # ignored\r\n"
    hcd = bytes.fromhex("4c fc 06 44 33 22 11 a1 b2 4e fc 04 88 77 66 55")
    wifi_address = input_file("wifi-address", b"02123456789A\n")
    bt_address = input_file("bt-address", b"10426387a9cb\n")
    output = directory / "stage"
    cmd = ["python3", "-B", RECIPE / "stage-radios.py", build, output,
           "--wifi-address", wifi_address, "--bt-address", bt_address]
    for flag, data in (("wifi-trx", trx), ("wifi-nvram", nvram), ("bt-hcd", hcd)):
        cmd.extend([f"--{flag}", hashlib.sha256(data).hexdigest(), input_file(flag, data)])

    def rejected(index, data, reason, *, rehash):
        failed = cmd.copy()
        failed[index] = input_file("invalid", data)
        if rehash:
            failed[index - 1] = hashlib.sha256(data).hexdigest()
        result = subprocess.run(failed, capture_output=True, text=True)
        assert result.returncode == 1 and reason in result.stderr, result.stderr
        assert not output.exists()

    rejected(cmd.index("--wifi-trx") + 2, trx + b"x", "SHA-256 mismatch", rehash=False)
    rejected(cmd.index("--wifi-trx") + 2, trx[:-1] + b"X", "CRC mismatch", rehash=True)
    rejected(cmd.index("--bt-hcd") + 2, hcd[:-1], "invalid BCM43569A2 HCD", rehash=True)
    rejected(cmd.index("--wifi-address") + 1, b"00904c1a0900\n", "invalid factory address", rehash=False)
    subprocess.run(cmd, check=True)
    firmware = output / "initramfs/lib/firmware/brcm"
    combined = (firmware / "brcmfmac43569.bin").read_bytes()
    expected_nvram = b"a=12\0b=3\0\0\0\0"
    assert combined[28:] == code + expected_nvram
    length, crc, flags, code_len, entry, nvlen = struct.unpack_from("<6I", combined, 4)
    assert (length, flags, code_len, entry, nvlen) == (len(combined), 0x10020, len(code), 0x1020304, 12)
    assert crc == zlib.crc32(combined[12:]) ^ 0xFFFFFFFF
    assert (firmware / "BCM43569A2-rook.hcd").read_bytes() == hcd
    dtbs = []
    for revision in ("evt", "hvt"):
        dtb = output / f"rook-{revision}.dtb"
        assert get(dtb, BT, "status") == "okay"
        assert get(dtb, BT, "local-bd-address", "bx") == "cb a9 87 63 42 10"
        assert get(build / dtb.name, BT, "status") == "disabled"
        dtbs.append(dtb.read_bytes())
    payload = (output / "Image.gz-dtb").read_bytes()
    inflater = zlib.decompressobj(31)
    assert inflater.decompress(payload) == (build / "out/arch/arm64/boot/Image").read_bytes()
    assert inflater.unused_data == b"".join(dtbs)
    return output / "initramfs/etc/rook/wifi-address"


def check_wifi_start(directory, address):
    for name, script in {
        "readlink": ('case "$2" in */driver) echo /drivers/brcmfmac ;; '
                     '*) echo "/devices/$ROOK_USB/musb-hdrc/usb2/2-1/2-1:1.0" ;; esac\n'),
        "ip": 'echo "ip $*" >> "$RADIO_LOG"\n',
        "wpa_supplicant": 'echo "wpa_supplicant $*" >> "$RADIO_LOG"\n',
    }.items():
        path = directory / name
        path.write_text("#!/bin/sh\n" + script)
        path.chmod(0o755)
    config = directory / "wpa.conf"
    config.touch()
    log = directory / "radio.log"
    env = dict(os.environ, PATH=f"{directory}:{os.environ['PATH']}", RADIO_LOG=str(log))
    args = ["sh", RECIPE / "start-wifi.sh", "wlan2", config, address]
    failed = subprocess.run(args, env=dict(env, ROOK_USB="11200000.usb"), capture_output=True)
    assert failed.returncode != 0 and not log.exists()
    subprocess.run(args, env=dict(env, ROOK_USB="11270000.usb"), check=True)
    assert log.read_text().splitlines() == ["ip link set dev wlan2 down",
                                          "ip link set dev wlan2 address 02:12:34:56:78:9a",
                                          f"wpa_supplicant -Dnl80211 -i wlan2 -c {config}"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("build", type=Path, help="kernel output built with --connectivity")
    args = parser.parse_args()
    build = args.build.resolve()
    config = (build / "effective.config").read_text().splitlines()
    for opt in ("USB_MUSB_DUAL_ROLE", "USB_INVENTRA_DMA", "BRCMFMAC_USB", "BT_HCIUART_BCM"):
        assert f"CONFIG_{opt}=y" in config
    assert not any(opt in config for opt in ("CONFIG_MTK_COMBO=y", "CONFIG_MTK_COMBO=m"))
    assert 'CONFIG_EXTRA_FIRMWARE=""' in config
    for revision in ("evt", "hvt"):
        check_dtb(build / f"rook-{revision}.dtb", revision)
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        check_wifi_start(directory, run_stager(build, directory))
    print("Rook radio contracts passed: effective config, EVT/HVT DTBs, staging and Wi-Fi handoff")


if __name__ == "__main__":
    main()
