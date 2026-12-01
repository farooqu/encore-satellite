from contextlib import redirect_stderr, redirect_stdout
import hashlib
import io
from pathlib import Path
import re
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import clean_install


class CleanInstallTests(unittest.TestCase):
    def test_cli_defaults_and_backup_lifetime(self):
        tag = "biscuit-v0.10.0-dev.12"
        for outcome in ("preflight", "success", "install failed", "reboot failed"):
            with self.subTest(outcome=outcome), tempfile.TemporaryDirectory() as tmp:
                home = Path(tmp)
                argv = ["clean_install.py", "--version", "0.10.0-dev.12"]
                if outcome != "preflight":
                    argv.append("--apply")
                stderr = io.StringIO()
                backup = home / "encore-biscuit-backup-0123456789ab"

                def command(*argv, **kwargs):
                    if argv == ("adb", "-d", "get-serialno"):
                        return SimpleNamespace(stdout=b"USB123\n")
                    if argv == ("adb", "-s", "USB123", "reboot"):
                        self.assertTrue((backup / "cache.img").exists())
                        if outcome == "reboot failed":
                            raise RuntimeError(outcome)
                    return SimpleNamespace(stdout=b"false\n" if argv[-1] == "--is-shallow-repository" else b"fixture")

                def install(args, *, clean):
                    self.assertEqual((args.serial, args.twrp_sha256, args.backup_dir), ("USB123", None, backup / "boot"))
                    self.assertEqual(clean.tag, tag)
                    if args.apply:
                        backup.mkdir()
                        (backup / "cache.img").write_bytes(b"retained")
                        clean.backup_path = backup
                    if outcome == "install failed":
                        raise RuntimeError(outcome)

                with patch.object(clean_install.sys, "argv", argv), patch.object(clean_install.os, "umask"), \
                        patch.object(Path, "home", return_value=home), patch.object(clean_install.shutil, "which", return_value=True), \
                        patch.object(clean_install.secrets, "token_hex", return_value="0123456789ab"), \
                        patch.object(clean_install, "github", return_value=[[]]), \
                        patch.object(clean_install, "select_release", return_value=(tag, "digest")), \
                        patch.object(clean_install, "install_native", side_effect=install), \
                        patch.object(clean_install, "command", side_effect=command) as run, \
                        redirect_stdout(io.StringIO()), redirect_stderr(stderr):
                    if outcome.endswith("failed"):
                        with self.assertRaises(SystemExit) as stopped:
                            clean_install.main()
                        self.assertEqual(stopped.exception.code, 1)
                        self.assertIn(str(backup), stderr.getvalue())
                        self.assertEqual((backup / "cache.img").read_bytes(), b"retained")
                    else:
                        clean_install.main()
                        self.assertFalse(backup.exists())
                    reboots = [call for call in run.call_args_list if call.args[0] == "adb" and call.args[-1] == "reboot"]
                    self.assertEqual(len(reboots), int(outcome in ("success", "reboot failed")))

    def test_multiple_usb_devices_require_explicit_selection(self):
        error = subprocess.CalledProcessError(1, "adb", stderr=b"more than one device")
        with patch.object(clean_install, "command", side_effect=error) as run:
            with self.assertRaisesRegex(ValueError, "connect exactly one USB Dot"):
                clean_install.select_serial(None)
            self.assertEqual(run.call_args.args, ("adb", "-d", "get-serialno"))
            run.reset_mock()
            self.assertEqual(clean_install.select_serial("USB123"), "USB123")
            run.assert_not_called()

    def test_release_selection_uses_version_not_publish_order(self):
        def release(tag, *, immutable=True, native=True):
            seed = "encore-native-seed.zip" if native else "encore.zip"
            return {"tag_name": tag, "draft": False, "immutable": immutable,
                    "assets": [{"name": seed}, {"name": "receipt.jws"},
                               {"name": "receipt.json", "digest": "sha256:" + "a" * 64}]}

        releases = [release("biscuit-v0.10.0-dev.9"), release("biscuit-v0.10.0-dev.12"),
                    release("biscuit-v0.10.0-dev.13", native=False),
                    release("biscuit-v0.10.0-dev.14", immutable=False), release("android-v2.0.0")]
        self.assertEqual(clean_install.select_release(releases, None), ("biscuit-v0.10.0-dev.12", "a" * 64))
        self.assertEqual(clean_install.select_release(releases, "0.10.0-dev.9")[0], "biscuit-v0.10.0-dev.9")
        with self.assertRaisesRegex(ValueError, "no matching immutable"):
            clean_install.select_release(releases, "biscuit-v0.10.0-dev.14")
        releases[1]["assets"][-1]["digest"] = None
        with self.assertRaisesRegex(ValueError, "no GitHub SHA-256"):
            clean_install.select_release(releases, None)

    def test_requires_twrp_on_the_selected_serial(self):
        installer = clean_install.CleanInstall("tag", "source")
        for state, version in ((b"device", b"3.7"), (b"recovery", b""), (b"recovery", b"3.7")):
            with self.subTest(state=state, version=version), patch.object(
                clean_install, "command", return_value=SimpleNamespace(stdout=state + b"\n"),
            ) as run:
                adb = SimpleNamespace(prefix=["adb", "-s", "serial123"], shell=lambda _: version)
                if state == b"recovery" and version:
                    installer.check_recovery(adb)
                else:
                    with self.assertRaisesRegex(ValueError, "installed TWRP"):
                        installer.check_recovery(adb)
                self.assertEqual(run.call_args.args, ("adb", "-s", "serial123", "get-state"))

    def test_wipe_refuses_extra_mounts_and_preserves_neighboring_data(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            installer = clean_install.CleanInstall("tag", "source")
            (root / "cache/.encore-install-lock").mkdir(parents=True)
            (root / "data/lost+found").mkdir(parents=True)
            files = [root / p for p in ("cache/.hidden", "data/visible", "data/..hidden", "data/lost+found/recovered")]
            for file in files:
                file.write_bytes(b"old state")
            neighbor = root / "system"
            neighbor.write_bytes(b"keep")
            (root / "data/escape").symlink_to(neighbor)
            info = root / "mountinfo"
            expected = ("20 10 179:15 / /cache rw - ext4 /dev/cache rw\n"
                        "21 10 179:16 / /data rw - ext4 /dev/userdata rw\n")

            def fake_shell(script):
                # Execute the same mount guard and deletion logic against isolated directories.
                guard, body = script.split("\ncd /\n", 1)
                guard = (guard.replace("$(cat /sys/class/block/mmcblk0p15/dev)", "179:15")
                         .replace("$(cat /sys/class/block/mmcblk0p16/dev)", "179:16")
                         .replace("/proc/self/mountinfo", str(info)))
                body = re.sub(r"/(?:cache|data)\b", lambda m: str(root) + m[0], body)
                subprocess.run(["sh", "-eu", "-c", guard + body], check=True)

            adb = SimpleNamespace(shell=fake_shell)
            for mount in ("22 10 179:16 / /sdcard rw - ext4 /dev/userdata rw\n",
                          "22 10 179:16 /media /sdcard rw - ext4 /dev/userdata rw\n",
                          "22 21 0:13 / /data/mounted rw - tmpfs tmpfs rw\n",
                          "22 21 179:16 / /data rw - ext4 /dev/userdata rw\n"):
                with self.subTest(mount=mount):
                    info.write_text(expected + mount)
                    with self.assertRaises(subprocess.CalledProcessError):
                        installer.wipe(adb, [])
                    self.assertTrue(all(file.exists() for file in files))
            info.write_text(expected)
            installer.wipe(adb, [])
            self.assertEqual(list((root / "cache").iterdir()), [root / "cache/.encore-install-lock"])
            self.assertEqual(list((root / "data").rglob("*")), [root / "data/lost+found"])
            self.assertEqual(neighbor.read_bytes(), b"keep")

    def test_backup_unmounts_only_the_verified_twrp_media_alias(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            info, operations = root / "mountinfo", root / "operations"
            base = ("22 0 179:16 / /data rw,relatime - ext4 /dev/userdata rw\n"
                    "24 0 179:15 / /cache rw,relatime - ext4 /dev/cache rw\n")
            media = "23 0 179:16 /media /sdcard rw,relatime - ext4 /dev/userdata rw\n"

            def shell(script):
                if "/size" in script:
                    return b"1"  # Stop after mount preparation, before reading partitions.
                script = (script.replace("$(cat /sys/class/block/mmcblk0p15/dev)", "179:15")
                          .replace("$(cat /sys/class/block/mmcblk0p16/dev)", "179:16")
                          .replace("/proc/self/mountinfo", '"$INFO"')
                          .replace("/cache/.encore-install-lock", f"{root}/lock"))
                subprocess.run(["sh", "-eu", "-c", '''
sync() { :; }
mountpoint() { awk -v path="$2" '$5 == path { found = 1 } END { exit !found }' "$INFO"; }
umount() {
  mountpoint -q "$1" || return 1
  printf '%s\n' "$1" >> "$OPS"
  awk -v path="$1" '$5 != path' "$INFO" > "$INFO.next"
  mv "$INFO.next" "$INFO"
}
''' + script], check=True, env={"INFO": str(info), "OPS": str(operations)})

            installer = clean_install.CleanInstall("tag", "source")
            adb = SimpleNamespace(shell=shell)
            for unexpected in (media.replace("/media", "/"), media + media,
                               media + "25 23 0:13 / /sdcard/nested rw - tmpfs tmpfs rw\n"):
                with self.subTest(unexpected=unexpected):
                    info.write_text(base + unexpected)
                    with self.assertRaises(subprocess.CalledProcessError):
                        installer.backup(adb, root / "backup", 1)
                    self.assertFalse(operations.exists())
            info.write_text(base + media)
            with self.assertRaisesRegex(ValueError, "partition is too small"):
                installer.backup(adb, root / "backup", 1)
            self.assertEqual(operations.read_text().splitlines(), ["/sdcard", "/data", "/cache"])
            self.assertEqual(info.read_text(), "")

    def test_raw_backup_rejects_same_size_wrong_bytes(self):
        size = 9 << 20
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp) / "backup"
            digest = hashlib.sha256(b"x" * size).hexdigest()

            def shell(body):
                if "/size" in body:
                    return str(size // 512).encode()
                return (digest + "  partition\n").encode()

            def stream(*_, stdout, **kwargs):
                stdout.truncate(size)

            adb = SimpleNamespace(prefix=["adb", "-s", "serial123"], shell=shell)
            with patch.object(clean_install, "command", side_effect=stream):
                with self.assertRaisesRegex(ValueError, "backup read-back mismatch"):
                    clean_install.CleanInstall("tag", "source").backup(adb, directory, 1)
            self.assertFalse((directory / "SHA256SUMS").exists())
