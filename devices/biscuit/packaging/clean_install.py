#!/usr/bin/env python3
"""Clean-install a signed native Encore release from Biscuit TWRP recovery."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

from install import device_name, install_native

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "release"))
import pipeline

HEX = re.compile(r"[a-f0-9]{64}")
TAG = re.compile(r"biscuit-v(\d+\.\d+\.\d+(?:-dev\.\d+)?)")


def command(*args, timeout=30, **kwargs):
    return subprocess.run(args, check=True, timeout=timeout, **kwargs)


def github(endpoint, *flags):
    return json.loads(command("gh", "api", f"repos/{pipeline.REPOSITORY}/releases{endpoint}", *flags,
                              stdout=subprocess.PIPE).stdout)


def select_serial(serial):
    if serial is None:
        try:
            serial = command("adb", "-d", "get-serialno", stdout=subprocess.PIPE).stdout.decode().strip()
        except subprocess.CalledProcessError:
            raise ValueError("connect exactly one USB Dot in TWRP or pass --serial") from None
    if serial == "unknown" or not re.fullmatch(r"[A-Za-z0-9_.:-]+", serial) or serial.startswith("-"):
        raise ValueError("invalid USB serial")
    return serial


def select_release(releases, version):
    candidates = []
    for release in releases:
        tag = release["tag_name"]
        match = TAG.fullmatch(tag)
        if not match or release["draft"] or release.get("immutable") is not True:
            continue
        if version is not None and version not in (tag, match[1]):
            continue
        assets = {asset["name"]: asset for asset in release["assets"]}
        if not any(name.endswith("-native-seed.zip") for name in assets) or "receipt.jws" not in assets:
            continue
        candidates.append((pipeline.core_key(match[1]), tag, (assets.get("receipt.json", {}).get("digest") or "")))
    if not candidates:
        raise ValueError("no matching immutable signed native Biscuit release")
    _, tag, digest = max(candidates)
    if not digest.startswith("sha256:") or not HEX.fullmatch(digest[7:]):
        raise ValueError(f"{tag} has no GitHub SHA-256 for receipt.json; refusing installation")
    return tag, digest[7:]


def mount_guard(mode):
    # Device numbers catch alternate paths and bind mounts regardless of their
    # source spelling. Only the initial inspection permits TWRP's /sdcard alias.
    return f'''
c=$(cat /sys/class/block/mmcblk0p15/dev) || exit 1
d=$(cat /sys/class/block/mmcblk0p16/dev) || exit 1
test -n "$c" && test -n "$d" && test "$c" != "$d" || exit 1
awk -v c="$c" -v d="$d" -v mode={mode} '
  $3 == c || $3 == d || $5 ~ /^\\/(cache|data|sdcard)(\\/|$)/ {{
    for (i = 7; i <= NF && $i != "-"; i++) {{}}
    if ($(i+1) != "ext4") exit 1
    if (mode == "inspect" && $3 == d && ($4 == "/media" || $4 == "/media/0") && $5 == "/sdcard") {{
      if (++media > 1) exit 1
      next
    }}
    if ($3 == c && $5 == "/cache") {{ if (++cache > 1) exit 1 }}
    else if ($3 == d && $5 == "/data") {{ if (++data > 1) exit 1 }}
    else exit 1
    if ($4 != "/" || (mode == "wipe" && $6 !~ /^rw(,|$)/)) exit 1
  }}
  END {{
    if (mode == "wipe" && (cache != 1 || data != 1)) exit 1
    if (media) {{
      if (data != 1) exit 1
      print "/sdcard"
    }}
  }}
' /proc/self/mountinfo
'''


class CleanInstall:
    def __init__(self, tag, source):
        self.tag, self.source = tag, source

    def check_release(self, receipt):
        if pipeline.tag(receipt) != self.tag or receipt["source"] != self.source:
            raise ValueError("signed receipt does not match the requested release tag and source")

    def check_recovery(self, adb):
        state = command(*adb.prefix, "get-state", stdout=subprocess.PIPE).stdout.strip()
        if state != b"recovery" or not adb.shell("getprop ro.twrp.version").strip():
            raise ValueError("boot this Biscuit into its installed TWRP before running the installer")

    def wipe(self, adb, space):
        for mount, required in space:
            if int(adb.shell(f"df -Pk {mount} | awk 'END {{print $2}}'")) < required:
                raise ValueError(f"{mount} is too small for a clean install; nothing wiped")
        print("Clearing cache and userdata without a backup; do not disconnect.", flush=True)
        adb.shell("cd /; media=$(" + mount_guard("inspect") + ''')
if [ -n "$media" ]; then umount /sdcard; fi
''' + mount_guard("wipe") + '''
for root in /cache /data; do
  test -d "$root"; test ! -L "$root"
  test ! -L "$root/lost+found"
  if [ -e "$root/lost+found" ]; then test -d "$root/lost+found"; fi
done
for root in /cache /data /cache/lost+found /data/lost+found; do
  if [ ! -d "$root" ]; then continue; fi
  for entry in "$root"/* "$root"/.[!.]* "$root"/..?*; do
    if [ ! -e "$entry" ] && [ ! -L "$entry" ]; then continue; fi
    case "$entry" in
      /cache/lost+found|/data/lost+found|/cache/.encore-install-lock)
        test -d "$entry"; test ! -L "$entry"; continue;;
    esac
    rm -rf -- "$entry"
    test ! -e "$entry"; test ! -L "$entry"
  done
done
if [ "${TMPDIR:-}" = /data/local/tmp ]; then umask 077; mkdir -p /data/local/tmp; fi
sync
''')
        for mount, required in space:
            if int(adb.shell(f"df -Pk {mount} | awk 'END {{print $4}}'")) < required:
                raise ValueError(f"insufficient free space after clearing {mount}; stay in recovery")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--serial", help="exact USB serial in TWRP (default: the only USB device)")
    parser.add_argument("--version", help="version or biscuit-v… tag (default: highest signed native version with that tag prefix)")
    parser.add_argument("--twrp-sha256", help="optionally pin the full recovery partition to a trusted SHA-256")
    parser.add_argument("--name", help="new DNS device name")
    parser.add_argument("--wifi-ssid", help="optional WPA2 seed; prompts privately for the passphrase on --apply")
    parser.add_argument("--apply", action="store_true", help="WIPE /cache and /data without a backup, install, and reboot")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        if args.twrp_sha256 is not None and not HEX.fullmatch(args.twrp_sha256):
            raise ValueError("supply the independently verified full TWRP SHA-256")
        for tool in ("gh", "git", "openssl", "adb"):
            if shutil.which(tool) is None:
                raise ValueError(f"required host tool not found: {tool}")
        args.serial = select_serial(args.serial)
        device_name(args.serial, args.name)
        if command("git", "-C", str(ROOT), "rev-parse", "--is-shallow-repository", stdout=subprocess.PIPE).stdout.strip() != b"false":
            raise ValueError("run from a full Encore source checkout")
        pages = github("?per_page=100", "--paginate", "--slurp")
        tag, args.receipt_sha256 = select_release((r for page in pages for r in page), args.version)
        print(f"Selected {tag} for {args.serial}.", flush=True)
        with tempfile.TemporaryDirectory(prefix="encore-biscuit-") as tmp:
            directory = Path(tmp)
            args.candidate = directory / "candidate"
            command("gh", "release", "download", tag, "--repo", pipeline.REPOSITORY,
                    "--dir", str(args.candidate), timeout=1800)
            # Fetch source objects but do not switch branches or execute release code.
            git = ("git", "-C", str(ROOT))
            source_ref = f"refs/tags/{tag}"
            command(*git, "fetch", "--no-tags", f"https://github.com/{pipeline.REPOSITORY}.git", source_ref, timeout=300)
            source = command(*git, "rev-parse", "FETCH_HEAD^{commit}", stdout=subprocess.PIPE).stdout.decode().strip()
            args.public_key = directory / "biscuit-root.pem"
            with args.public_key.open("xb") as out:
                command("openssl", "pkey", "-pubin", "-inform", "DER", "-pubout",
                        input=pipeline.BISCUIT_ARM64_ROOT, stdout=out)
            install_native(args, clean=CleanInstall(tag, source))
            if args.apply:
                command("adb", "-s", args.serial, "reboot")
    except (EOFError, KeyboardInterrupt, ValueError, KeyError, IndexError, OSError, RuntimeError,
            subprocess.SubprocessError, zipfile.BadZipFile, tarfile.TarError) as error:
        parser.exit(1, f"Encore clean install stopped: {error}\n"
                    "If in recovery, stay there and inspect the error before retrying.\n")
    if args.apply:
        print(f"Installed {tag} and requested normal boot.")
    else:
        print("No wipe or install performed. Stay in TWRP to run with --apply.")


if __name__ == "__main__":
    main()
