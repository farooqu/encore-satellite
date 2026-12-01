#!/usr/bin/env python3
"""Clean-install a signed native Encore release from Biscuit TWRP recovery."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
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
TAG = re.compile(r"biscuit-v?(\d+\.\d+\.\d+(?:-dev\.\d+)?)")
PARTITIONS = (("cache", 15), ("data", 16))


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
    # source spelling. Only backup preparation may see TWRP's /sdcard alias.
    return f'''
c=$(cat /sys/class/block/mmcblk0p15/dev) || exit 1
d=$(cat /sys/class/block/mmcblk0p16/dev) || exit 1
test -n "$c" && test -n "$d" && test "$c" != "$d" || exit 1
awk -v c="$c" -v d="$d" -v mode={mode} '
  $3 == c || $3 == d || $5 ~ /^\\/(cache|data|sdcard)(\\/|$)/ {{
    if (mode == "unmounted") exit 1
    for (i = 7; i <= NF && $i != "-"; i++) {{}}
    if ($(i+1) != "ext4") exit 1
    if (mode == "inspect" && $3 == d && $4 == "/media" && $5 == "/sdcard") {{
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
        self.backup_path = None

    def check_release(self, receipt):
        if pipeline.tag(receipt) != self.tag or receipt["source"] != self.source:
            raise ValueError("signed receipt does not match the requested release tag and source")

    def check_recovery(self, adb):
        state = command(*adb.prefix, "get-state", stdout=subprocess.PIPE).stdout.strip()
        if state != b"recovery" or not adb.shell("getprop ro.twrp.version").strip():
            raise ValueError("boot this Biscuit into its installed TWRP before running the installer")

    def backup(self, adb, directory, rootfs_bytes):
        # The generic preflight already verified the device, GPT and recovery.
        adb.shell("media=$(" + mount_guard("inspect") + ''')
cd /; sync
if mountpoint -q /cache; then
  test ! -e /cache/.encore-install-lock; test ! -L /cache/.encore-install-lock
fi
if [ -n "$media" ]; then umount /sdcard; fi
for root in /data /cache; do
  if mountpoint -q "$root"; then umount "$root"; fi
done
''' + mount_guard("unmounted"))
        sizes = [512 * int(adb.shell(f"cat /sys/class/block/mmcblk0p{number}/size"))
                 for _, number in PARTITIONS]
        if sizes[0] <= 2 * rootfs_bytes + (8 << 20) or sizes[1] <= 8 << 20:
            raise ValueError("cache or userdata partition is too small for a clean install")
        if shutil.disk_usage(directory.parent).free < sum(sizes) + (64 << 20):
            raise ValueError("not enough host space for full cache, userdata, and boot backups")
        directory.mkdir(mode=0o700)
        self.backup_path = directory.absolute()
        print(f"Saving temporary rollback backups to {self.backup_path}", flush=True)
        checksums = []
        for (name, number), size in zip(PARTITIONS, sizes):
            path = f"/dev/block/mmcblk0p{number}"
            target = directory / f"{name}.img"
            print(f"Backing up {name} ({size:,} bytes) before wiping.", flush=True)
            with target.open("xb") as out:
                command(*adb.prefix, "exec-out", "cat", path, stdout=out, timeout=3600)
                out.flush()
                os.fsync(out.fileno())
            if target.stat().st_size != size:
                raise ValueError(f"incomplete {name} backup; nothing wiped")
            with target.open("rb") as stream:
                digest = hashlib.file_digest(stream, "sha256").hexdigest()
            if adb.shell(mount_guard("unmounted") + f"sha256sum {path}").decode().partition(" ")[0] != digest:
                raise ValueError(f"{name} backup read-back mismatch; nothing wiped")
            checksums.append(f"{digest}  {target.name}\n")
        with (directory / "SHA256SUMS").open("x") as out:
            out.writelines(checksums)
            out.flush()
            os.fsync(out.fileno())
        for path in (directory, directory.parent):
            fd = os.open(path, os.O_RDONLY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)

    def wipe(self, adb, space):
        print("Backups verified. Clearing cache and userdata; do not disconnect.", flush=True)
        adb.shell(mount_guard("wipe") + '''
cd /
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
    parser.add_argument("--version", help="Biscuit release tag or version (default: newest signed native release)")
    parser.add_argument("--twrp-sha256", help="optionally pin the full recovery partition to a trusted SHA-256")
    parser.add_argument("--backup-dir", type=Path, help="new private rollback directory (default: generated in your home directory)")
    parser.add_argument("--name", help="new DNS device name")
    parser.add_argument("--wifi-ssid", help="optional WPA2 seed; prompts privately for the passphrase on --apply")
    parser.add_argument("--apply", action="store_true", help="BACK UP AND WIPE /cache and /data, install, and reboot")
    args = parser.parse_args()
    os.umask(0o077)
    clean = None
    try:
        if args.twrp_sha256 is not None and not HEX.fullmatch(args.twrp_sha256):
            raise ValueError("supply the independently verified full TWRP SHA-256")
        if args.backup_dir is None:
            args.backup_dir = Path.home() / f"encore-biscuit-backup-{secrets.token_hex(6)}"
        if args.backup_dir.exists() or args.backup_dir.is_symlink() or not args.backup_dir.parent.is_dir():
            raise ValueError("backup directory must not exist and its parent must exist")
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
            args.backup_dir = args.backup_dir / "boot"
            clean = CleanInstall(tag, source)
            install_native(args, clean=clean)
            if args.apply:
                command("adb", "-s", args.serial, "reboot")
    except (EOFError, KeyboardInterrupt, ValueError, KeyError, IndexError, OSError, RuntimeError,
            subprocess.SubprocessError, zipfile.BadZipFile, tarfile.TarError) as error:
        location = f"\nBackup files (possibly incomplete): {clean.backup_path}" if clean and clean.backup_path else ""
        parser.exit(1, f"Encore clean install stopped: {error}\n"
                    f"If in recovery, stay there and inspect any backups before retrying.{location}\n")
    if args.apply:
        print(f"Installed {tag} and requested normal boot.")
        try:
            shutil.rmtree(clean.backup_path)
        except OSError as error:
            print(f"Could not finish removing temporary backups at {clean.backup_path}: {error}", file=sys.stderr)
    else:
        print("No wipe or install performed. Stay in TWRP to run with --apply.")


if __name__ == "__main__":
    main()
