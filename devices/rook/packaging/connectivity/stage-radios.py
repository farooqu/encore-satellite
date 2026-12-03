#!/usr/bin/env python3
"""Stage owner-reviewed Rook radio inputs for a private bench initramfs."""

import argparse
import gzip
import hashlib
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import tempfile
import zlib


TRX = struct.Struct("<4s6I")
BT_NODE = "/soc/serial@11003000/bluetooth"
BT_FIRMWARE = "brcm/BCM43569A2-rook.hcd"


def reviewed(argument):
    digest, filename = argument
    data = Path(filename).read_bytes()
    if hashlib.sha256(data).hexdigest() != digest.lower():
        raise ValueError(f"SHA-256 mismatch: {filename}")
    return data


def wifi_image(firmware, nvram):
    if len(firmware) < TRX.size:
        raise ValueError("short Wi-Fi TRX header")
    magic, length, crc, flags, code, entry, nvlen = TRX.unpack_from(firmware)
    if (magic != b"HDR0" or flags >> 16 != 1 or not flags & 0x20
            or flags & 0x53 or nvlen or not code
            or length != len(firmware) or length != TRX.size + code):
        raise ValueError("need an uncompressed TRX v1 with no embedded NVRAM")
    # Broadcom starts with all bits set and does not complement the result.
    if crc != zlib.crc32(firmware[12:]) ^ 0xFFFFFFFF:
        raise ValueError("Wi-Fi TRX CRC mismatch")

    if not nvram or len(nvram) >= 32 * 1024 or b"\0" in nvram:
        raise ValueError("need Rook's separate text NVRAM (under 32 KiB)")
    entries = [line.split(b"#", 1)[0].strip() for line in nvram.splitlines()]
    entries = [line for line in entries if line]
    if not entries or any(not re.fullmatch(rb"[!-~]+=[ -~]+", line) for line in entries):
        raise ValueError("invalid Wi-Fi NVRAM key/value data")
    variables = b"\0".join(entries) + b"\0\0"
    variables += bytes(-len(variables) % 4)

    combined = bytearray(TRX.pack(magic, length + len(variables), 0,
                                  flags, code, entry, len(variables)))
    combined.extend(firmware[TRX.size:])
    combined.extend(variables)
    struct.pack_into("<I", combined, 8, zlib.crc32(combined[12:]) ^ 0xFFFFFFFF)
    return combined


def check_patchram(data):
    # Rook's BCM43569A2 patch consists of Write_RAM and a final Launch_RAM.
    offset = 0
    writes = 0
    while offset + 3 <= len(data):
        opcode, size = struct.unpack_from("<HB", data, offset)
        offset += 3 + size
        if opcode == 0xFC4E and size == 4 and offset == len(data) and writes:
            return
        if opcode != 0xFC4C or size <= 4 or offset > len(data):
            break
        writes += 1
    raise ValueError("invalid BCM43569A2 HCD records")


def factory_address(path, *, ethernet=False):
    value = Path(path).read_bytes().strip()
    if not re.fullmatch(rb"[0-9a-fA-F]{12}", value):
        raise ValueError(f"need twelve hexadecimal factory address digits: {path}")
    address = bytes.fromhex(value.decode("ascii"))
    if (address in (bytes(6), b"\xff" * 6)
            or (ethernet and (address[0] & 1 or address == bytes.fromhex("00904c1a0900")))):
        raise ValueError(f"invalid factory address: {path}")
    return address


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("kernel_build", type=Path)
    parser.add_argument("output", type=Path, help="new private staging directory")
    for name in ("wifi-trx", "wifi-nvram", "bt-hcd"):
        parser.add_argument(f"--{name}", nargs=2, required=True, metavar=("REVIEWED_SHA256", "FILE"))
    parser.add_argument("--wifi-address", required=True, help="private copy of IDME mac_addr")
    parser.add_argument("--bt-address", required=True, help="private copy of IDME bt_mac_addr")
    args = parser.parse_args()

    os.umask(0o077)
    try:
        if args.output.exists() or args.output.is_symlink():
            raise ValueError("staging directory already exists")
        wifi = wifi_image(reviewed(args.wifi_trx), reviewed(args.wifi_nvram))
        bt = reviewed(args.bt_hcd)
        check_patchram(bt)
        wifi_address = factory_address(args.wifi_address, ethernet=True)
        bt_address = factory_address(args.bt_address)
        if wifi_address == bt_address:
            raise ValueError("Wi-Fi and Bluetooth must have distinct factory addresses")

        with tempfile.TemporaryDirectory(dir=args.output.parent) as tmp:
            stage = Path(tmp) / "root"
            firmware = stage / "initramfs/lib/firmware"
            (firmware / "brcm").mkdir(parents=True)
            (firmware / "brcm/brcmfmac43569.bin").write_bytes(wifi)
            (firmware / BT_FIRMWARE).write_bytes(bt)
            etc = stage / "initramfs/etc/rook"
            etc.mkdir(parents=True)
            (etc / "wifi-address").write_text(wifi_address.hex(":") + "\n", encoding="ascii")

            with (stage / "Image.gz-dtb").open("wb") as image:
                with gzip.GzipFile(filename="", fileobj=image, mode="wb", mtime=0) as compressed:
                    with (args.kernel_build / "out/arch/arm64/boot/Image").open("rb") as kernel:
                        shutil.copyfileobj(kernel, compressed)
                for revision in ("evt", "hvt"):
                    dtb = stage / f"rook-{revision}.dtb"
                    shutil.copyfile(args.kernel_build / dtb.name, dtb)
                    if subprocess.check_output(["fdtget", "-t", "s", dtb, BT_NODE,
                                                "firmware-name"], text=True).strip() != BT_FIRMWARE:
                        raise ValueError(f"unexpected firmware name in {dtb.name}")
                    # Linux bdaddr_t is least-significant octet first.
                    subprocess.run(["fdtput", "-t", "bx", dtb, BT_NODE, "local-bd-address",
                                    *(f"{b:02x}" for b in reversed(bt_address))], check=True)
                    subprocess.run(["fdtput", "-t", "s", dtb, BT_NODE, "status", "okay"], check=True)
                    image.write(dtb.read_bytes())
            stage.rename(args.output)
    except (OSError, ValueError, subprocess.CalledProcessError) as err:
        parser.exit(1, f"{parser.prog}: {err}\n")


if __name__ == "__main__":
    main()
