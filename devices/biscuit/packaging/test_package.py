"""Development bundle/provisioning contracts, without physical device claims."""

import gzip
import io
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import sys
import tarfile
import tempfile
import unittest
import warnings
import zipfile
from argparse import Namespace
from contextlib import redirect_stdout
from types import SimpleNamespace
from unittest.mock import patch

import install
import package
import kernel_artifact


def kernel_fixture(bluetooth=True, padding=0, board=b"biscuit"):
    config = b'CONFIG_ARCH_MTK_PROJECT="biscuit"\n'
    config += b"CONFIG_BT=y\nCONFIG_BT_HCIVHCI=y\n" if bluetooth else b"# CONFIG_BT is not set\n"
    payload = gzip.compress(b"vmlinux:IKCFG_ST" + gzip.compress(config, mtime=0) + b"IKCFG_ED", mtime=0) + b"x" * padding
    header = bytearray(48)
    struct.pack_into("<I", header, 36, 0x016f2818)
    struct.pack_into("<I", header, 44, len(header) + len(payload))
    trees = b"".join(struct.pack(">II", 0xd00dfeed, 40 + len(value)) + b"\0" * 32 + value
                     for value in (board + b"-evt", board + b"-min-evt"))
    return bytes(header) + payload + trees


def kernel_provenance(image):
    return {"schema": 1, "target": "biscuit", "inputs": kernel_artifact.inputs(),
            "inputs_sha256": kernel_artifact.identity(), "hardware_qualified": False,
            "files": {"zImage-dtb": package.sha(image), "zImage-dtb.config": "1" * 64,
                      "zImage-dtb.System.map": "2" * 64, "source.tar.gz": "3" * 64}}


def write_bundle(path, rootfs, ramdisk, revision, userspace="b" * 64, target="biscuit", kernel=None):
    kernel = kernel_fixture() if kernel is None else kernel
    record = kernel_provenance(kernel)
    files = {"rootfs.tar.gz": rootfs, "initramfs.gz": ramdisk, "kernel.zImage-dtb": kernel,
             "kernel.json": json.dumps(record).encode()}
    base = {"userspace_sha256": userspace, "kernel_inputs_sha256": record["inputs_sha256"],
            "kernel_sha256": package.sha(kernel), "initramfs_sha256": package.sha(ramdisk)}
    manifest = {"schema": 1, "target": target, "backend": "incubator", "format": "encore-biscuit-v1", "channel": "dev",
                "source_commit": "a" * 40, "package_revision": revision, "base": base,
                "base_sha256": package.sha(json.dumps(base, sort_keys=True).encode()),
                "files": {n: package.sha(b) for n, b in files.items()}}
    with zipfile.ZipFile(path, "w") as archive:
        archive.writestr("manifest.json", json.dumps(manifest))
        for name, data in files.items():
            archive.writestr(name, data)
    return package.sha(path.read_bytes())


class ADBTests(unittest.TestCase):
    def test_legacy_transport_preserves_binary_data_and_requires_remote_success(self):
        scratch = package.ROOT / ".amp/in/orb-backup"
        scratch.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=scratch) as directory:
            root = Path(directory)
            adb = root / "adb"
            # Legacy exec-out loses stdin; raw shell forwards it including EOF.
            # Both merge stderr and lose remote status. No real ADB is contacted.
            adb.write_text('#!/usr/bin/env python3\n'
                           'import os, signal, subprocess, sys\n'
                           'assert sys.argv[1:3] == ["-s", "test-unit"]\n'
                           'raw_shell = sys.argv[3:5] == ["shell", "-T"]\n'
                           'assert raw_shell or sys.argv[3] == "exec-out"\n'
                           'args = sys.argv[5:] if raw_shell else sys.argv[4:]\n'
                           'if len(args) == 1: args = ["sh", "-c", args[0]]\n'
                           'child = subprocess.Popen(args, stdin=None if raw_shell else subprocess.PIPE, stderr=subprocess.STDOUT, start_new_session=True)\n'
                           'try: child.wait(timeout=3)\n'
                           'except subprocess.TimeoutExpired:\n'
                           '    os.killpg(child.pid, signal.SIGKILL); child.wait(); sys.exit(24)\n'
                           'sys.exit(0)\n')
            adb.chmod(0o755)
            with patch.dict(os.environ, {"PATH": str(root) + ":" + os.environ["PATH"]}):
                transport = install.ADB("test-unit")
                payload = b"\x00\xff\r\nprivate input ' ; $()\nENCORE_STATUS_not-a-trailer:0\n"
                self.assertEqual(transport.shell(f"head -c {len(payload)}", payload), payload)
                self.assertEqual(transport.shell("printf 'first; '; printf second"), b"first; second")
                target = root / "quoted ' file"
                for data in (payload, b"", bytes(range(256)) * 4097):
                    with self.subTest(size=len(data)):
                        transport.write(str(target), data)
                        self.assertEqual(target.read_bytes(), data)
                for command, status in (("exit 7", 7), (f"head -c {len(payload)}; exit 9", 9), ("false; printf unsafe", 1)):
                    with self.subTest(command=command), self.assertRaisesRegex(
                            RuntimeError, f"remote exit status {status}$") as failure:
                        transport.shell(command, payload)
                    self.assertNotIn("private input", str(failure.exception))
                # A disconnected shell must not turn missing status into success.
                adb.write_text('#!/bin/sh\nexit 0\n')
                with self.assertRaisesRegex(RuntimeError, "no valid remote exit status"):
                    transport.shell("true")


class ProvisioningTests(unittest.TestCase):
    def test_default_custom_and_invalid_names(self):
        self.assertRegex(install.device_name("unit-one"), r"^encore-biscuit-[0-9a-f]{6}$")
        self.assertEqual(install.device_name("unit-one"), install.device_name("unit-one"))
        self.assertNotEqual(install.device_name("unit-one"), install.device_name("unit-two"))
        self.assertEqual(install.device_name("unit-one", "office-speaker"), "office-speaker")
        for name in ("", "Office Speaker", "-office", "office-", "office;reboot", "a" * 64):
            with self.subTest(name=name), self.assertRaises(ValueError):
                install.device_name("serial", name)

    def test_wifi_escaping_and_known_wpa_vector(self):
        # Published WPA PBKDF2 test vector, not an expectation from our helper.
        config = install.wifi_config("IEEE", "password").decode()
        self.assertIn("psk=f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e", config)
        self.assertIn("ssid=49454545", config)
        injected = install.wifi_config('a"\nnetwork={', "long password").decode()
        self.assertEqual(injected.count("network={"), 1)
        for ssid, password in (("", "password"), ("é" * 17, "password"), ("ok", "short"), ("ok", "bad\npassword")):
            with self.assertRaises(ValueError):
                install.wifi_config(ssid, password)

    def test_boot_image_preserves_kernel_addresses_and_removes_android_root(self):
        page = 2048
        kernel = kernel_fixture()
        header = bytearray(page)
        header[:8] = b"ANDROID!"
        struct.pack_into("<9I", header, 8, len(kernel), 0x40008000, 9, 0x44000000, 0, 0, 0x40000100, page, 0)
        command = b'console=tty0 root=/dev/old skip_initramfs dm="system none ro,0 1 android-verity" androidboot.serialno=example'
        header[64:64 + len(command)] = command
        original = bytes(header) + kernel.ljust(page, b"\0") + b"oldramdis".ljust(page, b"\0")
        result = package.boot_image(original, b"new ramdisk")
        self.assertEqual(result[page:page+len(kernel)], kernel)
        self.assertEqual(struct.unpack_from("<I", result, 20)[0], 0x44000000)
        self.assertEqual(struct.unpack_from("<I", result, 16)[0], 11)
        self.assertEqual(result[2*page:2*page+11], b"new ramdisk")
        self.assertEqual(result[64:576].split(b"\0")[0], b"console=tty0 androidboot.serialno=example")
        for invalid in (b"", original[:3000], original.replace(b"ANDROID!", b"INVALID!", 1)):
            with self.assertRaises(ValueError):
                package.boot_image(invalid, b"replacement")

    def test_replacement_kernel_requires_embedded_ble_config_and_identical_device_trees(self):
        old = kernel_fixture(bluetooth=False)
        new = kernel_fixture(padding=4096)
        header = bytearray(2048)
        header[:8] = b"ANDROID!"
        struct.pack_into("<9I", header, 8, len(old), 0x40008000, 3, 0x44000000, 0, 0, 0x40000100, 2048, 0)
        recovery = bytes(header) + old.ljust(2048, b"\0") + b"old".ljust(2048, b"\0")
        image = package.boot_image(recovery, b"new init", new)
        self.assertEqual(struct.unpack_from("<I", image, 8)[0], len(new))
        self.assertEqual(struct.unpack_from("<I", image, 12)[0], 0x40008000)
        self.assertEqual(image[2048:2048 + len(new)], new)
        ramdisk_start = 2048 + (len(new) + 2047) // 2048 * 2048
        self.assertEqual(image[ramdisk_start:ramdisk_start + 8], b"new init")
        for invalid in (old, new[:-1], kernel_fixture(board=b"radar"), b"\x7fELF" + b"\0" * 100):
            with self.subTest(kernel=invalid[:48]), self.assertRaises(ValueError):
                package.boot_image(recovery, b"new init", invalid)


class SlotTests(unittest.TestCase):
    def setUp(self):
        backup = package.ROOT / ".amp/in/orb-backup"
        backup.mkdir(parents=True, exist_ok=True)
        self.temp = tempfile.TemporaryDirectory(dir=backup)
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.env = {**os.environ, "STORE": str(self.root), "BOOTED": str(self.root / "booted")}
        (self.root / "format").write_text("encore-biscuit-v1\n")
        for slot in ("a", "b"):
            init = self.root / "slots" / slot / "sbin/init"
            init.parent.mkdir(parents=True)
            init.write_text("#!/bin/sh\n")
            init.chmod(0o755)
        (self.root / "active").write_text("b\n")
        (self.root / "slots/a.state").write_text("good\n")
        (self.root / "slots/b.state").write_text("trial 2\n")

    def run_slot(self, command, success=True):
        result = subprocess.run(["sh", str(package.HERE / "slotctl"), command],
                                env=self.env, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0 if success else 1, result.stderr)
        return result.stdout.strip()

    def test_two_trial_boots_then_old_good_slot(self):
        self.assertEqual(self.run_slot("next"), "b")
        self.assertEqual(self.run_slot("next"), "b")
        self.assertEqual(self.run_slot("next"), "a")
        self.assertEqual((self.root / "slots/b.state").read_text(), "bad\n")
        self.assertEqual(self.run_slot("next"), "a")

    def test_held_candidate_requires_explicit_arm_before_trial_or_health_commit(self):
        (self.root / "slots/b.state").write_text("held\n")
        for _ in range(4):
            self.assertEqual(self.run_slot("next"), "b")
            self.assertEqual((self.root / "slots/b.state").read_text(), "held\n")
        (self.root / "booted").write_text("a\n")
        self.run_slot("arm", False)
        (self.root / "booted").write_text("b\n")
        self.run_slot("commit", False)
        self.run_slot("arm")
        self.assertEqual((self.root / "slots/b.state").read_text(), "trial 1\n")
        self.run_slot("arm", False)  # Cannot reset the budget by arming twice.
        self.assertEqual(self.run_slot("next"), "b")
        self.assertEqual((self.root / "slots/b.state").read_text(), "trial 0\n")
        self.assertEqual(self.run_slot("next"), "a")
        self.assertEqual((self.root / "slots/b.state").read_text(), "bad\n")

    def test_health_commit_and_both_initial_slots_fail_to_rescue(self):
        self.assertEqual(self.run_slot("next"), "b")
        (self.root / "booted").write_text("a\n")
        self.run_slot("commit", False)  # stale health callback cannot commit another slot
        (self.root / "booted").write_text("b\n")
        self.run_slot("commit")
        self.assertEqual((self.root / "slots/b.state").read_text(), "good\n")
        for _ in range(3):
            self.assertEqual(self.run_slot("next"), "b")
        (self.root / "slots/a.state").write_text("trial 2\n")
        (self.root / "slots/b.state").write_text("trial 0\n")
        self.assertEqual(self.run_slot("next"), "a")
        self.assertEqual(self.run_slot("next"), "a")
        self.run_slot("next", False)


class BundleTests(unittest.TestCase):
    def test_build_embeds_verified_project_kernel_and_rejects_damaged_or_wrong_inputs(self):
        backup = package.ROOT / ".amp/in/orb-backup"
        backup.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=backup) as directory:
            root = Path(directory)
            artifact = root / "kernel"
            artifact.mkdir()
            image = kernel_fixture()
            record = kernel_provenance(image)
            source = io.BytesIO()
            with tarfile.open(fileobj=source, mode="w:gz") as archive:
                license = tarfile.TarInfo("src/COPYING")
                license.size = len(b"kernel license")
                archive.addfile(license, io.BytesIO(b"kernel license"))
            for name, data in (("zImage-dtb", image), ("zImage-dtb.config", b"config"),
                               ("zImage-dtb.System.map", b"symbols"), ("source.tar.gz", source.getvalue())):
                (artifact / name).write_bytes(data)
                record["files"][name] = package.sha(data)
            (artifact / "provenance.json").write_text(json.dumps(record))
            elf = bytearray(52)
            elf[:6] = b"\x7fELF\x01\x01"
            struct.pack_into("<H", elf, 18, 40)
            struct.pack_into("<H", elf, 42, 32)
            binary = root / "runtime"
            binary.write_bytes(elf)
            music = root / "sendspin"
            (music / "notices").mkdir(parents=True)
            hardfloat = bytearray(elf)
            struct.pack_into("<I", hardfloat, 36, 0x400)
            (music / "encore-sendspin").write_bytes(hardfloat)
            (music / "source.tar.gz").write_bytes(source.getvalue())
            (music / "notices/README.txt").write_text("source and license notices")
            integration = package.ROOT / "platforms/linuxsendspin"
            inputs = [integration / "build.py", integration / "dependencies.lock.json", integration / "bridge_linux.go",
                      package.HERE / "sendspin.sh", *sorted(p for p in (integration / "native").rglob("*") if p.is_file())]
            music_record = {
                "schema": 1, "target": "armv7",
                "dependencies": json.loads((integration / "dependencies.lock.json").read_bytes()),
                "integration_sha256": {str(p.relative_to(package.ROOT)): package.sha(p.read_bytes()) for p in inputs},
                "artifacts": {str(p.relative_to(music)): package.sha(p.read_bytes()) for p in music.rglob("*") if p.is_file()},
            }
            (music / "provenance.json").write_text(json.dumps(music_record))
            base = root / "base.tar.gz"
            with tarfile.open(base, "w:gz") as archive:
                for name in ("bin/busybox.static", "sbin/wpa_supplicant", "sbin/wpa_cli", "lib/apk/db/installed",
                             "usr/bin/dbus-daemon", "usr/bin/dbus-uuidgen", "usr/lib/bluetooth/bluetoothd",
                             "usr/bin/flock",
                             "usr/sbin/iptables-legacy", "usr/sbin/ip6tables-legacy",
                             "usr/sbin/iptables-legacy-restore", "usr/sbin/ip6tables-legacy-restore"):
                    item = tarfile.TarInfo(name)
                    item.size = len(elf)
                    archive.addfile(item, io.BytesIO(elf))
            bundle = root / "bundle.zip"
            with patch("time.localtime", return_value=(2026, 1, 1, 0, 0, 0, 3, 1, -1)):
                package.build(base, binary, binary, binary, 7, bundle, artifact, music)
            first_build = bundle.read_bytes()
            with patch("time.localtime", return_value=(2027, 6, 2, 12, 34, 56, 2, 153, -1)):
                package.build(base, binary, binary, binary, 7, bundle, artifact, music)
            self.assertEqual(bundle.read_bytes(), first_build,
                             "identical package inputs must not depend on the build clock")
            manifest, files = install.load_bundle(bundle, package.sha(bundle.read_bytes()))
            self.assertEqual(files["kernel.zImage-dtb"], image)
            self.assertEqual(manifest["base"]["kernel_sha256"], package.sha(image))
            with tarfile.open(fileobj=io.BytesIO(files["rootfs.tar.gz"]), mode="r:gz") as archive:
                self.assertNotIn("usr/local/sbin/encore-ssh", archive.getnames())
                self.assertNotIn(b"encore-ssh", archive.extractfile("etc/inittab").read())
                self.assertEqual(json.load(archive.extractfile("etc/encore-kernel.json")), record)
                self.assertEqual(archive.extractfile("usr/share/licenses/encore/LICENSE").read(),
                                 (package.ROOT / "LICENSE").read_bytes())
                self.assertEqual(archive.extractfile("usr/share/licenses/encore/Linux-COPYING").read(), b"kernel license")
                for name in ("Alpine-NOTICE.txt", "FPGA-PROVENANCE.txt", "Go-Dependencies-NOTICE.txt",
                             "Android-Dependencies-NOTICE.txt", "MPL-2.0.txt",
                             "okhttp-public-suffix-list.dat"):
                    expected = package.HERE / name if name in ("Alpine-NOTICE.txt", "FPGA-PROVENANCE.txt") else package.ROOT / "licenses" / name
                    self.assertEqual(archive.extractfile("usr/share/licenses/encore/" + name).read(),
                                     expected.read_bytes())
                self.assertEqual(archive.extractfile("usr/share/licenses/encore/linux-LICENSE.techo5").read(),
                                 (package.ROOT / "platforms/linux/LICENSE.techo5").read_bytes())
                self.assertEqual(archive.extractfile("usr/share/licenses/encore/linux-NOTICE").read(),
                                 (package.ROOT / "platforms/linux/NOTICE").read_bytes())
                self.assertIn(b"Apache License", archive.extractfile("usr/share/licenses/encore/mixednet/LICENSE-APACHE-2.0.txt").read())
                self.assertIn(b"KISS FFT", archive.extractfile("usr/share/licenses/encore/mwwfront/NOTICE").read())
                self.assertIn(b"Mark Borgerding", archive.extractfile("usr/share/licenses/encore/Techo5-NOTICE.txt").read())
                self.assertEqual(archive.extractfile("usr/local/bin/encore-sendspin").read(), hardfloat)
                self.assertEqual(json.load(archive.extractfile("etc/encore-sendspin.json")), music_record)
            (music / "encore-sendspin").write_bytes(hardfloat + b"corrupt")
            with self.assertRaisesRegex(ValueError, "Sendspin artifact checksum"):
                package.build(base, binary, binary, binary, 8, bundle, artifact, music)
            (music / "encore-sendspin").write_bytes(hardfloat)
            music_record["target"] = "host"
            (music / "provenance.json").write_text(json.dumps(music_record))
            with self.assertRaisesRegex(ValueError, "Sendspin artifact inputs"):
                package.build(base, binary, binary, binary, 8, bundle, artifact, music)
            music_record["target"] = "armv7"
            (music / "provenance.json").write_text(json.dumps(music_record))
            for name in kernel_artifact.FILES:
                original = (artifact / name).read_bytes()
                (artifact / name).write_bytes(original + b"corrupt")
                with self.subTest(member=name), self.assertRaisesRegex(ValueError, "checksum|provenance"):
                    package.build(base, binary, binary, binary, 8, bundle, artifact, music)
                (artifact / name).write_bytes(original)
            record["inputs"]["lock"]["recipe"]["commit"] = "0" * 40
            (artifact / "provenance.json").write_text(json.dumps(record))
            with self.assertRaisesRegex(ValueError, "provenance"):
                package.build(base, binary, binary, binary, 8, bundle, artifact, music)

    def test_accepts_matching_bundle_rejects_tamper_wrong_target_and_unsafe_tar(self):
        backup = package.ROOT / ".amp/in/orb-backup"
        backup.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=backup) as directory:
            path = Path(directory) / "bundle.zip"

            def bundle(target="biscuit", extra=None):
                buf = io.BytesIO()
                with tarfile.open(fileobj=buf, mode="w") as archive:
                    for name, data in [("sbin/init", b"init"), ("usr/local/bin/encore-satellite", b"binary"),
                                       ("etc/encore-base", b"encore-biscuit-v1\n"), ("etc/inittab", b"init"), *([] if extra is None else [extra])]:
                        info = tarfile.TarInfo(name)
                        info.size = len(data)
                        archive.addfile(info, io.BytesIO(data))
                return write_bundle(path, gzip.compress(buf.getvalue()), b"initramfs", 3, target=target)

            digest = bundle()
            manifest, _ = install.load_bundle(path, digest)
            self.assertEqual(manifest["package_revision"], 3)
            with self.assertRaises(ValueError):
                install.load_bundle(path, "0" * 64)
            for target, extra in (("android-generic", None), ("biscuit", ("../escape", b"bad")),
                                  ("biscuit", ("/absolute", b"bad")), ("biscuit", ("etc/inittab", b"duplicate"))):
                digest = bundle(target, extra)
                with self.assertRaises(ValueError):
                    install.load_bundle(path, digest)

            # Even internally consistent digests cannot excuse a kernel without BLE.
            digest = bundle()
            with zipfile.ZipFile(path) as archive:
                rootfs = archive.read("rootfs.tar.gz")
            digest = write_bundle(path, rootfs, b"initramfs", 3, kernel=kernel_fixture(bluetooth=False))
            with self.assertRaisesRegex(ValueError, "Bluetooth/VHCI"):
                install.load_bundle(path, digest)
            digest = bundle()
            with zipfile.ZipFile(path) as archive:
                payload = {name: archive.read(name) for name in archive.namelist()}
            metadata = json.loads(payload["manifest.json"])
            metadata["backend"] = "assist"
            payload["manifest.json"] = json.dumps(metadata).encode()
            with zipfile.ZipFile(path, "w") as archive:
                for name, data in payload.items():
                    archive.writestr(name, data)
            with self.assertRaisesRegex(ValueError, "development bundle"):
                install.load_bundle(path, package.sha(path.read_bytes()))
            metadata["backend"] = "incubator"
            metadata["base"]["kernel_sha256"] = "0" * 64
            metadata["base_sha256"] = package.sha(json.dumps(metadata["base"], sort_keys=True).encode())
            payload["manifest.json"] = json.dumps(metadata).encode()
            with zipfile.ZipFile(path, "w") as archive:
                for name, data in payload.items():
                    archive.writestr(name, data)
            with self.assertRaisesRegex(ValueError, "Linux base identity"):
                install.load_bundle(path, package.sha(path.read_bytes()))


class RecoveryTests(unittest.TestCase):
    """Run the public installer and real shell/tar/dd against private regular files.

    This exercises transaction ordering and preservation, not kernel/flash behavior.
    Only adb transport and credential input are substituted.
    """

    def setUp(self):
        backup = package.ROOT / ".amp/in/orb-backup"
        backup.mkdir(parents=True, exist_ok=True)
        self.temp = tempfile.TemporaryDirectory(dir=backup)
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.device = self.root / "device"
        for directory in ("cache", "data", "dev/block/platform/test/by-name", "proc/idme", "sbin", "tools",
                          "sys/class/bluetooth", "sys/class/misc/vhci"):
            (self.device / directory).mkdir(parents=True)
        (self.device / "sys/class/misc/vhci/dev").write_text("10:137\n")
        for name, number in (("misc", 8), ("recovery", 12), ("cache", 15), ("userdata", 16)):
            partition = self.device / f"dev/block/mmcblk0p{number}"
            partition.write_bytes(b"original misc" if name == "misc" else b"")
            (self.device / f"dev/block/platform/test/by-name/{name}").symlink_to(partition)
        header = bytearray(2048)
        header[:8] = b"ANDROID!"
        kernel = kernel_fixture()
        struct.pack_into("<9I", header, 8, len(kernel), 0x40008000, 7, 0x44000000, 0, 0, 0x40000100, 2048, 0)
        self.twrp = bytes(header) + kernel.ljust(2048, b"\0") + b"ramdisk".ljust(2048, b"\0")
        (self.device / "dev/block/mmcblk0p12").write_bytes(self.twrp)
        (self.device / "proc/idme/device_type_id").write_bytes(b"A3S5BH2HU6VAYF\0")
        (self.device / "proc/mounts").write_text("".join(
            f"{self.device}/dev/block/mmcblk0p{number} {self.device}/{mount} ext4 rw 0 0\n"
            for mount, number in (("cache", 15), ("data", 16))))
        for filename, script in (("sbin/recovery", "exit 0"), ("tools/mountpoint", "exit 0"), ("tools/id", "echo 0"),
                                 ("tools/dd", 'for operand; do case "$operand" in conv=*) echo "dd: conv option disabled" >&2; exit 1;; esac; done\nexec /usr/bin/dd "$@"')):
            p = self.device / filename
            p.write_text("#!/bin/sh\n" + script + "\n")
            p.chmod(0o755)
        self.firmware = self.root / "firmware"
        self.firmware.mkdir()
        for filename in ("WMT_SOC.cfg", "WIFI_RAM_CODE_8163", "ROMv1_hdr.bin"):
            (self.firmware / filename).write_bytes(b"unit firmware" * 3)
        self.args = Namespace(command="install", serial="test-unit", name="kitchen-dot",
                              apply=True, allow_development=True, wifi_ssid="new-network",
                              backup_dir=self.root / "private-backup", firmware_dir=self.firmware,
                              bundle=self.root / "bundle.zip")
        self.fail_extract = False
        self.stock_ok = True
        owner = self

        class RecoveryADB(install.ADB):
            def shell(self, command, data=None):
                if command.startswith("if sh -s check "):
                    if owner.stock_ok:
                        return b"ENCORE_STOCK_OK\n"
                    return b"Stock radio firmware: system_b lacks the supported set\nENCORE_STOCK_FAILED\n"
                # A partial extraction destroys only the selected target. Raising
                # after this command tests that it was invalidated before writes.
                interrupted = owner.fail_extract and "tar -xzf" in command
                if interrupted:
                    command = command.split("tar -xzf")[0] + "touch /cache/encore/slots/b/partial"
                command = re.sub(r"(?<![\w/.-])(/cache|/data|/dev/block|/sbin/recovery|/proc/idme|/proc/mounts|/sys/class)",
                                 lambda m: str(owner.device) + m[0], command)
                result = subprocess.run(["sh", "-ec", command], input=data, capture_output=True,
                                        env={**os.environ, "PATH": str(owner.device / "tools") + ":" + os.environ["PATH"]})
                if result.returncode or interrupted:
                    raise RuntimeError("simulated recovery failure")
                return result.stdout.replace(str(owner.device).encode() + b"/dev/block", b"/dev/block")

        self.addCleanup(patch.stopall)
        patch.object(install, "ADB", RecoveryADB).start()
        self.passphrase = patch.object(install.getpass, "getpass", return_value="fresh-password").start()

    def bundle(self, revision, base="b" * 64, kernel=None):
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w") as archive:
            for name, data in (("sbin/init", b"#!/bin/sh\n"), ("usr/local/bin/encore-satellite", f"runtime-{revision}".encode()),
                               ("etc/encore-base", b"encore-biscuit-v1\n"), ("etc/inittab", b"init")):
                info = tarfile.TarInfo(name)
                info.size, info.mode = len(data), 0o755
                archive.addfile(info, io.BytesIO(data))
        self.args.sha256 = write_bundle(self.args.bundle, gzip.compress(buf.getvalue()),
                                        b"stable-initramfs", revision, base, kernel=kernel)

    def store(self, path):
        return self.device / "cache/encore" / path

    def test_dry_run_accepts_matching_partition_aliases_but_rejects_any_mismatch(self):
        self.bundle(1)
        self.args.apply = False
        aliases = self.device / "dev/block/platform/other/by-name"
        aliases.mkdir(parents=True)
        for name, number in (("misc", 8), ("recovery", 12), ("cache", 15), ("userdata", 16)):
            (aliases / name).symlink_to(self.device / f"dev/block/mmcblk0p{number}")
        readlink = self.device / "tools/readlink"
        readlink.write_text('#!/bin/sh\n[ "$#" -eq 2 ] || exit 1\nexec /usr/bin/readlink "$@"\n')
        readlink.chmod(0o755)
        install.install(self.args)
        self.assertFalse(self.store("").exists())
        (aliases / "misc").unlink()
        (aliases / "misc").symlink_to(self.device / "dev/block/mmcblk0p12")
        with self.assertRaisesRegex(ValueError, "unexpected misc partition layout"):
            install.install(self.args)
        self.assertFalse(self.store("").exists())
        self.assertEqual((self.device / "dev/block/mmcblk0p12").read_bytes(), self.twrp)

    def test_native_seed_installs_both_images_but_never_imports_enrollment(self):
        self.check_native_seed(clean=False)

    def test_native_clean_install_backs_up_boot_partitions_before_wiping(self):
        self.check_native_seed(clean=True)

    def check_native_seed(self, *, clean):
        import starter_install

        p = self.device / "dev/block"
        recovery = self.twrp.ljust(16 << 20, b"R")
        a, b = b"a" * (16 << 20), b"b" * (16 << 20)
        misc = bytes(0x360) + b"\0ABB\x01\x8f\x00" + b"preserved" * 80
        originals = {"boot_a": a, "boot_b": b, "recovery": recovery, "misc": misc}
        for number, value in zip((10, 11, 12, 8), originals.values()):
            (p / f"mmcblk0p{number}").write_bytes(value)
        (self.device / "tools/dd").write_text('#!/bin/sh\nexec /usr/bin/dd "$@" conv=notrunc\n')
        self.args.twrp_sha256 = package.sha(recovery)
        files = {"rootfs.tar.gz": b"new runtime", "boot_a.img": b"native A" * 512, "boot_b.img": b"native B" * 512}
        manifest = {"package_revision": 81}
        adb = install.ADB(self.args.serial)
        state = self.device / "data/encore"
        state.mkdir()
        (state / "wpa_supplicant.conf").write_bytes(b"old network")
        with self.assertRaisesRegex(RuntimeError, "simulated recovery failure"):
            starter_install.install_native_locked(adb, self.args, manifest, files, "native-dot")
        self.assertEqual((state / "wpa_supplicant.conf").read_bytes(), b"old network")
        self.assertEqual((p / "mmcblk0p10").read_bytes(), a)
        self.assertFalse(self.args.backup_dir.exists())

        def clear_enrollment():
            (state / "wpa_supplicant.conf").unlink()
            state.rmdir()

        def wipe(_adb, _space):
            for part, contents in originals.items():
                self.assertEqual((self.args.backup_dir / f"{part}.img").read_bytes(), contents)
            self.assertEqual((p / "mmcblk0p10").read_bytes(), a)
            clear_enrollment()

        def install_with_optional_wipe(args, run=install.install_native):
            hook = SimpleNamespace(check_release=lambda _: None, check_recovery=lambda _: None,
                                   backup=lambda *_: None, wipe=wipe) if clean else None
            if clean:
                args.twrp_sha256 = None  # The one-command default takes the baseline from TWRP.
            return run(args, clean=hook)

        if not clean:
            clear_enrollment()

        receipt = {"target": "biscuit", "artifact": {"name": "seed.zip", "sha256": "fixture digest"}}
        pipeline = SimpleNamespace(verify=lambda *_: receipt, native_starter=lambda _: True)
        argv = ["install.py", "install-native", "--serial", self.args.serial, "--name", "native-dot",
                "--candidate", str(self.root), "--public-key", "fixture.pem", "--receipt-sha256", "fixture digest",
                "--twrp-sha256", self.args.twrp_sha256, "--backup-dir", str(self.args.backup_dir), "--wifi-ssid", "IEEE"]
        self.passphrase.return_value = "password"
        with patch.dict(sys.modules, {"pipeline": pipeline}), patch.object(sys, "path", sys.path.copy()), \
                patch.object(install, "preflight"), \
                patch.object(install, "install_native", install_with_optional_wipe), \
                patch.object(starter_install, "load_native_bundle", return_value=(manifest, files)):
            with patch.object(sys, "argv", argv):
                install.main()
            self.passphrase.assert_not_called()
            self.assertEqual(state.exists(), clean)
            self.assertFalse(self.args.backup_dir.exists())
            with patch.object(sys, "argv", [*argv, "--apply"]):
                install.main()
        self.assert_preseeded_wifi()
        self.assertEqual(sorted(x.name for x in state.iterdir()), ["config.json", "wpa_supplicant.conf"])
        self.assertEqual(json.loads((state / "config.json").read_bytes()),
                         {"schema": 1, "name": "native-dot", "bluetooth_proxy": True, "sendspin": True})
        for slot, number, old in (("a", 10, a), ("b", 11, b)):
            image = files[f"boot_{slot}.img"]
            self.assertEqual((p / f"mmcblk0p{number}").read_bytes(), image + old[len(image):])
            self.assertEqual(self.store(f"native-ab-v1/slots/{slot}/rootfs.tar.gz").read_bytes(), files["rootfs.tar.gz"])
        self.assertEqual((p / "mmcblk0p8").read_bytes(), misc[:0x366] + b"\x8e" + misc[0x367:])
        self.assertEqual((p / "mmcblk0p12").read_bytes(), recovery)
        for name, value in originals.items():
            self.assertEqual((self.args.backup_dir / f"{name}.img").read_bytes(), value)

    def assert_preseeded_wifi(self):
        self.passphrase.assert_called_once()
        path = self.device / "data/encore/wpa_supplicant.conf"
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(path.read_bytes(), b"ctrl_interface=/run/wpa_supplicant\nupdate_config=0\nnetwork={\n"
                         b" ssid=49454545\n psk=f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e\n}\n")

    def test_fresh_arm64_install_needs_no_legacy_layout(self):
        self.check_fresh_arm64_install(seed=False)

    def test_fresh_arm64_install_can_preseed_wifi(self):
        self.check_fresh_arm64_install(seed=True)

    def check_fresh_arm64_install(self, seed):
        import starter_install

        p12 = self.device / "dev/block/mmcblk0p12"
        twrp = self.twrp.ljust(16 << 20, b"R")
        p12.write_bytes(twrp)
        image = b"native ARM64 recovery".ljust(4096, b"I")
        rootfs = b"verified AArch64 rootfs fixture"
        self.args.command = "install-arm64"
        self.args.twrp_sha256 = "0" * 64
        self.args.sha256 = "fixture digest"
        self.args.wifi_ssid = None
        (self.device / "tools/dd").write_text('#!/bin/sh\nexec /usr/bin/dd "$@" conv=notrunc\n')
        unrelated = self.device / "data/unrelated"
        unrelated.write_bytes(b"not Encore")
        manifest = {"package_revision": 1, "api_key_provisioning": True}
        with patch.object(starter_install, "load_bundle", return_value=(manifest, rootfs, image)):
            self.stock_ok = False
            for apply in (False, True):
                self.args.apply = apply
                with self.assertRaisesRegex(ValueError, "system_b lacks"):
                    install.install(self.args)
            self.assertFalse(self.args.backup_dir.exists())
            self.stock_ok = True
            with self.assertRaisesRegex(ValueError, "independently verified backup"):
                install.install(self.args)
            self.assertEqual(p12.read_bytes(), twrp)
            self.assertFalse(self.store("").exists())
            self.args.twrp_sha256 = package.sha(twrp)
            argv = ["install.py", "install", "--serial", self.args.serial, "--bundle", str(self.args.bundle),
                    "--sha256", self.args.sha256, "--twrp-sha256", self.args.twrp_sha256,
                    "--backup-dir", str(self.args.backup_dir), "--allow-development"]
            if seed:
                argv += ["--wifi-ssid", "IEEE"]
                self.passphrase.return_value = "password"
            with patch.object(sys, "argv", argv):
                install.main()
            self.passphrase.assert_not_called()
            self.assertFalse(self.store("").exists())
            if seed:
                def echo_fallback(*_):
                    warnings.warn("cannot turn off echo", install.getpass.GetPassWarning)
                with patch.object(sys, "argv", [*argv, "--apply"]), \
                        patch.object(install.getpass, "getpass", side_effect=echo_fallback), \
                        self.assertRaises(SystemExit) as error:
                    install.main()
                self.assertEqual(error.exception.code, 1)
                self.assertFalse(self.args.backup_dir.exists())
                self.assertFalse(self.store("").exists())
                self.assertEqual(p12.read_bytes(), twrp)
            with patch.object(sys, "argv", [*argv, "--apply"]):
                install.main()
            with self.assertRaises(RuntimeError):
                install.install(self.args)
        self.assertEqual(self.store("format").read_text(), starter_install.FORMAT + "\n")
        self.assertEqual(self.store("slots/a.state").read_text(), "held\n")
        self.assertEqual(self.store("slots/b/rootfs.tar.gz").read_bytes(), rootfs)
        self.assertFalse(self.store("firmware").exists())
        self.assertEqual(self.store("twrp.img").read_bytes(), twrp)
        self.assertEqual((self.args.backup_dir / "current-p12.img").read_bytes(), twrp)
        self.assertEqual(p12.read_bytes(), image + twrp[len(image):])
        self.assertEqual(unrelated.read_bytes(), b"not Encore")
        self.assertFalse((self.args.backup_dir / "encore-api-key.txt").exists())
        self.assertEqual(sorted(p.name for p in (self.device / "data/encore").iterdir()),
                         ["config.json", "wpa_supplicant.conf"] if seed else ["config.json"])
        if seed:
            self.assert_preseeded_wifi()
        else:
            self.passphrase.assert_not_called()
        config = json.loads((self.device / "data/encore/config.json").read_bytes())
        self.assertIs(config["bluetooth_proxy"], True)
        self.assertIs(config["sendspin"], True)

    def test_arm64_transition_publishes_only_after_flash_readback(self):
        self.check_arm64_transition(corrupt_readback=False)

    def test_arm64_transition_leaves_selector_unpublished_on_bad_readback(self):
        self.check_arm64_transition(corrupt_readback=True)

    def check_arm64_transition(self, corrupt_readback):
        import starter_install

        self.bundle(17)
        install.install(self.args)
        state = self.device / "data/encore"
        old_key = (state / "noise.psk").read_bytes()
        misc = self.device / "dev/block/mmcblk0p8"
        old_misc = misc.read_bytes()
        (self.device / "data/unrelated").write_bytes(b"not Encore")
        firmware = self.store("firmware/WMT_SOC.cfg").read_bytes()
        p12 = self.device / "dev/block/mmcblk0p12"
        current = b"current diagnostic".ljust(16 << 20, b"C")
        p12.write_bytes(current)
        twrp = self.twrp.ljust(16 << 20, b"T")
        self.store("twrp.img").write_bytes(twrp)
        self.store("twrp.img.sha256").write_text(package.sha(twrp) + "  twrp.img\n")
        self.args.command = "transition-arm64"
        self.args.backup_dir = self.root / "starter-backup"
        self.args.twrp_sha256 = "0" * 64
        (self.device / "tools/dd").write_text('#!/bin/sh\nexec /usr/bin/dd "$@" conv=notrunc\n')
        image = b"new recovery".ljust(4096, b"I")
        rootfs = b"verified clean rootfs fixture"
        real_shell = install.ADB.shell
        events = []

        def observed_shell(adb, command, data=None):
            if command.startswith("dd if="):
                self.assertFalse(self.store("format").exists())
                self.assertEqual((self.args.backup_dir / "current-p12.img").stat().st_size, len(current))
                self.assertTrue((self.args.backup_dir / "SHA256SUMS").is_file())
                self.assertEqual(sorted(p.name for p in state.iterdir()), ["config.json", "noise.psk"])
                events.append("flash")
            if command == f"cat {starter_install.P12}" and events == ["flash"]:
                events.append("read-back")
                if corrupt_readback:
                    result = real_shell(adb, command, data)
                    # A prefix-only check misses this fault in the preserved tail.
                    return result[:-1] + b"X"
            if command.startswith("mv /cache/encore/.arm64-transition/format"):
                self.assertEqual(events, ["flash", "read-back"])
                events.append("publish")
            return real_shell(adb, command, data)

        with patch.object(starter_install, "load_bundle", return_value=({"package_revision": 18}, rootfs, image)), \
                patch.object(install.ADB, "shell", observed_shell):
            with self.assertRaisesRegex(ValueError, "independently verified backup"):
                install.install(self.args)
            self.assertFalse(self.args.backup_dir.exists())
            self.assertEqual(self.store("format").read_text(), package.FORMAT + "\n")
            self.assertEqual((state / "noise.psk").read_bytes(), old_key)
            self.args.twrp_sha256 = package.sha(twrp)
            if corrupt_readback:
                with self.assertRaisesRegex(RuntimeError, "selector remains unpublished"):
                    install.install(self.args)
                self.assertEqual(events, ["flash", "read-back"])
            else:
                install.install(self.args)
                self.assertEqual(events, ["flash", "read-back", "publish"])
            with self.assertRaises(RuntimeError):
                install.install(self.args)  # never guess how to replay a transition
        if corrupt_readback:
            self.assertFalse(self.store("format").exists())
            self.assertEqual(self.store(".arm64-transition/format").read_text(), starter_install.FORMAT + "\n")
        else:
            self.assertEqual(self.store("format").read_text(), starter_install.FORMAT + "\n")
        for slot in "ab":
            self.assertEqual(self.store(f"slots/{slot}.state").read_text(), "held\n")
            self.assertEqual(self.store(f"slots/{slot}/rootfs.tar.gz").read_bytes(), rootfs)
        self.assertEqual(p12.read_bytes(), image + current[len(image):])
        self.assertEqual(misc.read_bytes(), old_misc)
        self.assertEqual(self.store("twrp.img").read_bytes(), twrp)
        self.assertEqual(self.store("firmware/WMT_SOC.cfg").read_bytes(), firmware)
        self.assertEqual(self.store("archive-arm32-before-18/slots/a.state").read_text(), "trial 2\n")
        self.assertEqual((self.device / "data/unrelated").read_bytes(), b"not Encore")
        self.assertEqual((self.device / "data/encore-archive-arm32-before-18/noise.psk").read_bytes(), old_key)
        self.assertNotEqual((state / "noise.psk").read_bytes(), old_key)
        self.assertEqual((state / "noise.psk").stat().st_mode & 0o777, 0o600)

    def test_clean_install_and_alternating_updates_preserve_identity_and_good_slot(self):
        self.bundle(1)
        self.args.apply = False
        install.install(self.args)
        self.assertFalse(self.store("").exists())  # default preflight makes no writes
        self.args.apply = True
        install.install(self.args)
        self.assertEqual((self.args.backup_dir / "recovery.img").read_bytes(), self.twrp)
        self.assertEqual(self.store("twrp.img").read_bytes(), self.twrp)
        self.assertEqual(self.store("slots/a.state").read_text(), "trial 2\n")
        self.assertEqual(self.store("slots/b.state").read_text(), "trial 2\n")
        config = self.device / "data/encore/config.json"
        self.assertEqual(json.loads(config.read_bytes()),
                         {"schema": 1, "name": "kitchen-dot", "bluetooth_proxy": True})
        key = self.device / "data/encore/noise.psk"
        self.assertEqual(key.read_bytes(), (self.args.backup_dir / "encore-api-key.txt").read_bytes())
        self.assertEqual(key.stat().st_mode & 0o777, 0o600)
        preserved = {p.name: p.read_bytes() for p in config.parent.iterdir()}
        for path in (config, config.parent / "wpa_supplicant.conf"):
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        with self.assertRaises(ValueError):
            install.install(self.args)  # no implicit factory reset
        (self.device / "sys/class/misc/vhci/dev").unlink()  # update staging recovery need not provide BLE
        self.args.command = "update"
        self.bundle(2)
        with self.assertRaises(ValueError):
            install.install(self.args)  # no healthy slot yet
        self.store("slots/a.state").write_text("good\n")
        active_manifest = self.store("slots/a/etc/encore-package.json")
        original_manifest = active_manifest.read_bytes()
        for field, wrong in (("backend", "assist"), ("channel", "stable")):
            record = json.loads(original_manifest)
            record[field] = wrong
            active_manifest.write_text(json.dumps(record))
            with self.assertRaisesRegex(ValueError, "preserve target, installed backend and channel"):
                install.install(self.args)
            self.assertEqual(self.store("active").read_text(), "a\n")
            self.assertEqual(self.store("slots/b.state").read_text(), "trial 2\n")
        active_manifest.write_bytes(original_manifest)
        for revision, old, target in ((2, "a", "b"), (3, "b", "a")):
            self.store(f"slots/{old}.state").write_text("good\n")
            old_payload = self.store(f"slots/{old}/usr/local/bin/encore-satellite").read_bytes()
            self.bundle(revision)
            install.install(self.args)
            self.assertEqual(self.store("active").read_text(), target + "\n")
            self.assertEqual(self.store(f"slots/{old}.state").read_text(), "good\n")
            self.assertEqual(self.store(f"slots/{old}/usr/local/bin/encore-satellite").read_bytes(), old_payload)
            self.assertEqual(self.store(f"slots/{target}/usr/local/bin/encore-satellite").read_bytes(), f"runtime-{revision}".encode())
            self.assertEqual({p.name: p.read_bytes() for p in config.parent.iterdir()}, preserved)
            self.store(f"slots/{target}.state").write_text("good\n")
            with self.assertRaises(ValueError):
                install.install(self.args)  # replay/downgrade is not an update
        self.assertEqual((self.device / "dev/block/mmcblk0p8").read_bytes(), b"original misc")
        self.assertEqual((self.device / "dev/block/mmcblk0p12").read_bytes(), self.store("linux.img").read_bytes())

    def test_interrupted_update_never_selects_or_leaves_partial_fallback_good(self):
        self.bundle(1)
        install.install(self.args)
        self.store("slots/a.state").write_text("good\n")
        self.store("slots/b.state").write_text("good\n")
        original = self.store("slots/a/usr/local/bin/encore-satellite").read_bytes()
        self.args.command = "update"
        self.bundle(2, base="c" * 64)
        with self.assertRaises(ValueError):
            install.install(self.args)
        self.assertEqual(self.store("slots/b.state").read_text(), "good\n")
        self.bundle(2)
        self.fail_extract = True
        with self.assertRaises(RuntimeError):
            install.install(self.args)
        self.assertEqual(self.store("active").read_text(), "a\n")
        self.assertEqual(self.store("slots/a.state").read_text(), "good\n")
        self.assertEqual(self.store("slots/a/usr/local/bin/encore-satellite").read_bytes(), original)
        self.assertEqual(self.store("slots/b.state").read_text(), "bad\n")
        self.assertFalse(self.store(".install-lock").exists())
        self.assertFalse(self.store(".staging").exists())

    def test_default_ble_setup_has_no_wifi_migration_or_live_recovery_bluetooth_requirement(self):
        self.bundle(1)
        self.args.wifi_ssid = None
        self.args.name = None
        (self.device / "sys/class/misc/vhci/dev").unlink()
        install.install(self.args)
        self.assertFalse((self.device / "data/encore/wpa_supplicant.conf").exists())
        config = json.loads((self.device / "data/encore/config.json").read_bytes())
        self.assertEqual(config["name"], install.device_name("test-unit"))
        self.assertIs(config["bluetooth_proxy"], True)

    def test_stock_recovery_installs_bundled_kernel_without_live_bluetooth(self):
        replacement = kernel_fixture(padding=4096)
        self.bundle(1, kernel=replacement)
        old_kernel = kernel_fixture(bluetooth=False)
        header = bytearray(self.twrp[:2048])
        struct.pack_into("<I", header, 8, len(old_kernel))
        self.twrp = bytes(header) + old_kernel.ljust(2048, b"\0") + b"ramdisk".ljust(2048, b"\0")
        partition = self.device / "dev/block/mmcblk0p12"
        partition.write_bytes(self.twrp)
        (self.device / "sys/class/misc/vhci/dev").unlink()
        self.args.apply = False
        install.install(self.args)
        self.assertFalse(self.store("").exists())
        self.assertEqual(partition.read_bytes(), self.twrp)
        self.args.apply = True
        install.install(self.args)
        self.assertEqual(self.store("twrp.img").read_bytes(), self.twrp)
        self.assertEqual((self.args.backup_dir / "recovery.img").read_bytes(), self.twrp)
        image = partition.read_bytes()
        size = struct.unpack_from("<I", image, 8)[0]
        self.assertEqual(image[2048:2048+size], replacement)
        self.assertEqual(image, self.store("linux.img").read_bytes())

    def test_app_update_rejects_kernel_change_without_touching_good_slots_or_recovery(self):
        self.bundle(1)
        install.install(self.args)
        self.store("slots/a.state").write_text("good\n")
        before = {str(p.relative_to(self.store(""))): p.read_bytes()
                  for p in self.store("").rglob("*") if p.is_file()}
        recovery = (self.device / "dev/block/mmcblk0p12").read_bytes()
        self.args.command = "update"
        self.bundle(2, kernel=kernel_fixture(padding=4096))
        with self.assertRaisesRegex(ValueError, "incompatible Linux base"):
            install.install(self.args)
        self.assertEqual({str(p.relative_to(self.store(""))): p.read_bytes()
                          for p in self.store("").rglob("*") if p.is_file()}, before)
        self.assertEqual((self.device / "dev/block/mmcblk0p12").read_bytes(), recovery)

    def test_update_dry_run_checks_accessible_storage_and_never_writes(self):
        self.bundle(1)
        self.args.command, self.args.apply = "update", False
        with self.assertRaisesRegex(ValueError, "existing compatible Encore"):
            install.install(self.args)
        self.assertFalse(self.store("").exists())
        self.args.command, self.args.apply = "install", True
        install.install(self.args)
        self.args.command, self.args.apply = "update", False
        self.bundle(2)
        with self.assertRaisesRegex(ValueError, "has not passed health"):
            install.install(self.args)
        self.store("slots/a.state").write_text("good\n")
        before = {str(p): p.read_bytes() for p in self.device.rglob("*") if p.is_file()}
        with redirect_stdout(io.StringIO()) as output:
            install.install(self.args)
        self.assertIn("update eligibility passed", output.getvalue())
        self.assertEqual({str(p): p.read_bytes() for p in self.device.rglob("*") if p.is_file()}, before)
        self.bundle(1)
        with self.assertRaisesRegex(ValueError, "non-increasing"):
            install.install(self.args)
        self.bundle(2, base="c" * 64)
        with self.assertRaisesRegex(ValueError, "incompatible Linux base"):
            install.install(self.args)
        self.bundle(2)
        self.store("linux.img").write_bytes(b"damaged")
        with self.assertRaisesRegex(ValueError, "recovery image is damaged"):
            install.install(self.args)

    def test_unmounted_update_dry_run_enumerates_unchecked_eligibility(self):
        self.bundle(2)
        self.args.command, self.args.apply = "update", False
        (self.device / "proc/mounts").write_text("")
        with redirect_stdout(io.StringIO()) as output:
            install.install(self.args)
        for text in ("UNCHECKED", "active slot", "backend/channel", "Linux base", "highest revision", "recovery image integrity"):
            self.assertIn(text, output.getvalue())
        self.assertNotIn("preflight passed", output.getvalue())
        self.assertFalse(self.store("").exists())

    def test_apply_rechecks_eligibility_under_lock_after_successful_dry_run(self):
        self.bundle(1)
        install.install(self.args)
        self.store("slots/a.state").write_text("good\n")
        self.args.command, self.args.apply = "update", False
        self.bundle(2)
        install.install(self.args)
        original = install.update_eligibility

        def changed_after_dry_run(adb, manifest, store):
            self.assertTrue(self.store(".install-lock").is_dir())
            self.store("highest-revision").write_text("2\n")
            return original(adb, manifest, store)

        self.args.apply = True
        with patch.object(install, "update_eligibility", side_effect=changed_after_dry_run):
            with self.assertRaisesRegex(ValueError, "non-increasing"):
                install.install(self.args)
        self.assertEqual(self.store("active").read_text(), "a\n")
        self.assertFalse(self.store(".staging").exists())


if __name__ == "__main__":
    unittest.main()
