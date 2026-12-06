from contextlib import redirect_stderr, redirect_stdout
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
    def test_cli_reboots_only_after_a_successful_apply(self):
        tag = "biscuit-v0.10.0-dev.12"
        for outcome in ("preflight", "success", "install failed", "reboot failed"):
            with self.subTest(outcome=outcome):
                argv = ["clean_install.py", "--version", "0.10.0-dev.12"]
                if outcome != "preflight":
                    argv.append("--apply")
                stderr = io.StringIO()

                def command(*argv, **kwargs):
                    if argv == ("adb", "-d", "get-serialno"):
                        return SimpleNamespace(stdout=b"USB123\n")
                    if argv == ("adb", "-s", "USB123", "reboot") and outcome == "reboot failed":
                        raise RuntimeError(outcome)
                    return SimpleNamespace(stdout=b"false\n" if argv[-1] == "--is-shallow-repository" else b"fixture")

                def install(args, *, clean):
                    self.assertEqual((args.serial, args.twrp_sha256), ("USB123", None))
                    self.assertEqual(args.apply, outcome != "preflight")
                    self.assertEqual(clean.tag, tag)
                    if outcome == "install failed":
                        raise RuntimeError(outcome)

                with patch.object(clean_install.sys, "argv", argv), patch.object(clean_install.os, "umask"), \
                        patch.object(clean_install.shutil, "which", return_value=True), \
                        patch.object(clean_install, "github", return_value=[[]]), \
                        patch.object(clean_install, "select_release", return_value=(tag, "digest")), \
                        patch.object(clean_install, "install_native", side_effect=install), \
                        patch.object(clean_install, "command", side_effect=command) as run, \
                        redirect_stdout(io.StringIO()), redirect_stderr(stderr):
                    if outcome.endswith("failed"):
                        with self.assertRaises(SystemExit) as stopped:
                            clean_install.main()
                        self.assertEqual(stopped.exception.code, 1)
                        self.assertIn(outcome, stderr.getvalue())
                    else:
                        clean_install.main()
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
                    release("biscuit-v0.10.0-dev.14", immutable=False), release("android-v2.0.0"),
                    release("biscuit-0.10.0")]
        self.assertEqual(clean_install.select_release(releases, None), ("biscuit-v0.10.0-dev.12", "a" * 64))
        self.assertEqual(clean_install.select_release(releases, "0.10.0-dev.9")[0], "biscuit-v0.10.0-dev.9")
        self.assertEqual(clean_install.select_release([*releases, release("biscuit-v0.10.0")], None)[0],
                         "biscuit-v0.10.0")
        with self.assertRaisesRegex(ValueError, "no matching immutable"):
            clean_install.select_release(releases, "biscuit-0.10.0")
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
            info, unmounted = root / "mountinfo", root / "unmounted"
            expected = ("20 10 179:15 / /cache rw - ext4 /dev/cache rw\n"
                        "21 10 179:16 / /data rw - ext4 /dev/userdata rw\n")
            media = "22 10 179:16 /media /sdcard rw - ext4 /dev/userdata rw\n"

            def fake_shell(script):
                if script.startswith("df -Pk "):
                    return b"8191"
                # Execute the same mount guard and deletion logic against isolated directories.
                guard, body = script.split("\nfor root ", 1)
                guard = (guard.replace("$(cat /sys/class/block/mmcblk0p15/dev)", "179:15")
                         .replace("$(cat /sys/class/block/mmcblk0p16/dev)", "179:16")
                         .replace("/proc/self/mountinfo", '"$INFO"'))
                body = re.sub(r"/(?:cache|data)\b", lambda m: str(root) + m[0], "\nfor root " + body)
                subprocess.run(["sh", "-eu", "-c", '''
umount() {
  test "$1" = /sdcard
  printf '%s\n' "$1" >> "$UNMOUNTED"
  awk '$5 != "/sdcard"' "$INFO" > "$INFO.next"
  mv "$INFO.next" "$INFO"
}
''' + guard + body], check=True, env={"INFO": str(info), "UNMOUNTED": str(unmounted)})

            adb = SimpleNamespace(shell=fake_shell)
            for mount in (media.replace("/media", "/"), media.replace("/media", "/media/1"), media + media,
                          media + "25 22 0:13 / /sdcard/nested rw - tmpfs tmpfs rw\n",
                          "22 21 0:13 / /data/mounted rw - tmpfs tmpfs rw\n",
                          "22 21 179:16 / /data rw - ext4 /dev/userdata rw\n"):
                with self.subTest(mount=mount):
                    info.write_text(expected + mount)
                    with self.assertRaises(subprocess.CalledProcessError):
                        installer.wipe(adb, [])
                    self.assertTrue(all(file.exists() for file in files))
                    self.assertFalse(unmounted.exists())
            info.write_text(expected + media)
            with self.assertRaisesRegex(ValueError, "too small.*nothing wiped"):
                installer.wipe(adb, [("/cache", 8192)])
            self.assertTrue(all(file.exists() for file in files))
            self.assertFalse(unmounted.exists())
            for alias in (media, media.replace("/media", "/media/0")):
                with self.subTest(alias=alias):
                    for file in files:
                        file.write_bytes(b"old state")
                    info.write_text(expected + alias)
                    unmounted.unlink(missing_ok=True)
                    installer.wipe(adb, [])
                    self.assertEqual(unmounted.read_text(), "/sdcard\n")
                    self.assertEqual(info.read_text(), expected)
                    self.assertEqual(list((root / "cache").iterdir()), [root / "cache/.encore-install-lock"])
                    self.assertEqual(list((root / "data").rglob("*")), [root / "data/lost+found"])
                    self.assertEqual(neighbor.read_bytes(), b"keep")
