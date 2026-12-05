"""Execute trial service contracts without any device or mounts."""
import hashlib
import os
from pathlib import Path
import pty
import select
import shlex
import shutil
import signal
import subprocess
import tempfile
import time
import unittest

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]


def eventually(check, seconds=5):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if check():
            return
        time.sleep(.025)
    raise AssertionError("condition did not become true")


class RuntimeTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=ROOT / ".amp/in/orb-backup")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        busybox, flock = shutil.which("busybox"), shutil.which("flock")
        self.assertIsNotNone(busybox, "BusyBox required for runtime fixtures")
        self.assertIsNotNone(flock, "util-linux flock required for runtime fixtures")
        launcher = self.root / "test-busybox"
        # Ubuntu BusyBox lacks flock. Exercise the real lock even when the
        # supervisor's PATH is empty, without altering the device script.
        launcher.write_text(f'#!/bin/sh\nif [ "$1" = flock ]; then shift; exec {shlex.quote(flock)} "$@"; fi\n'
                            f'exec {shlex.quote(busybox)} "$@"\n')
        launcher.chmod(0o700)
        self.bb = str(launcher)

    def test_ota_app_can_write_archive_larger_than_its_log_cap(self):
        runtime = self.root / "run/encore"
        (runtime / "services/app").mkdir(parents=True)
        (runtime / "arm64-installed.json").touch()
        base = self.root / "encore-base"
        base.write_text("encore-biscuit-arm64-starter-v1\n")
        relay = self.root / "boot-log"
        source = (HERE / "runtime-service").read_text().replace("/bin/busybox.static", self.bb)
        source = source.replace("/run/encore", str(runtime))
        source = source.replace("/etc/encore-base", str(base))
        source = source.replace("/usr/local/bin/encore-satellite", str(relay))
        begin, end = source.index("run() {"), source.index('if test "${2:-}" = worker;')
        source = source[:begin] + f'''run() {{
  "$BB" dd if=/dev/zero of={self.root}/archive bs=1024 count=512 2>/dev/null
  "$BB" dd if=/dev/zero bs=1024 count=640 2>/dev/null
  printf 'worker survived\n' > {self.root}/finished
}}
''' + source[end:]
        for status in (0, 1):
            with self.subTest(relay_status=status):
                (self.root / "finished").unlink(missing_ok=True)
                relay.write_text(f'#!/bin/sh\nset -eu\ntest "$*" = "--boot-log app"\n'
                                 f'head -c 131072\nexit {status}\n')
                relay.chmod(0o700)
                result = subprocess.run([self.bb, "sh", "-s", "app", "worker"], input=source.encode(),
                                        check=True, capture_output=True, timeout=10)
                self.assertEqual((self.root / "archive").stat().st_size, 512 * 1024)
                self.assertEqual(len(result.stdout), 128 * 1024)
                self.assertTrue((self.root / "finished").exists())

    def test_stock_firmware_checks_both_slots_but_loads_only_a(self):
        root = self.root
        for directory in ("tmp", "run/encore", "dev/block", "bin"):
            (root / directory).mkdir(parents=True)
        mountinfo = root / "mountinfo"
        mountinfo.touch()
        script = (HERE / "stock-firmware").read_text().replace('[ -b "$devices/$node" ]', '[ -f "$devices/$node" ]')
        for path in ("work=/tmp;", "work=/run/encore;", "devices=/dev", "sys=/sys/class/block"):
            variable, location = path.split("=", 1)
            script = script.replace(path, f"{variable}={root}/{location[1:]}")
        script = script.replace("/proc/self/mountinfo", str(mountinfo))
        files = {}
        for record in script.split("'"):
            if len(record.split()) == 3 and len(record.split()[0]) == 64:
                _, _, name = record.split()
                payload = name.encode()
                files[name] = payload
                script = script.replace(record, f"{hashlib.sha256(payload).hexdigest()} {len(payload)} {name}")
        self.assertEqual(len(files), 4)
        for slot, number in (("a", 13), ("b", 14)):
            node = f"mmcblk0p{number}"
            (root / f"dev/{node}").touch()
            (root / f"dev/block/{node}").touch()
            sysfs = root / f"sys/class/block/{node}"
            sysfs.mkdir(parents=True)
            (sysfs / "uevent").write_text(f"PARTNAME=system_{slot}\n")
            (sysfs / "dev").write_text(f"179:{number}\n")
            stock = root / f"{node}/system/vendor/firmware"
            stock.mkdir(parents=True)
            (root / node / "vendor").symlink_to("/system/vendor")
            (root / node / "etc").symlink_to("/system/etc")
            for name, payload in files.items():
                (stock / name).write_bytes(payload)
        for name, body in (
            ("mount", 'test "$*" = "-t ext4 -o ro,noload,nosuid,nodev,noexec $5 $6"\n'
                      'echo "${5##*/}" >> "$FIXTURE/mounted"\ncp -a "$FIXTURE/${5##*/}/." "$6/"'),
            ("umount", 'rm -rf "$1/system" "$1/vendor" "$1/etc"'),
        ):
            command = root / "bin" / name
            command.write_text("#!/bin/sh\nset -eu\n" + body + "\n")
            command.chmod(0o700)
        env = {**os.environ, "PATH": f"{root / 'bin'}:{os.environ['PATH']}", "FIXTURE": str(root)}

        def run(mode):
            (root / "mounted").write_text("")
            return subprocess.run([self.bb, "sh", "-s", mode], input=script, text=True, env=env, capture_output=True)

        result = run("check")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((root / "mounted").read_text(), "mmcblk0p13\nmmcblk0p14\n")
        self.assertFalse(list((root / "tmp").iterdir()))
        # Same size, different bytes: system_b is checked, not just present.
        b_file = root / "mmcblk0p14/system/vendor/firmware/WMT_SOC.cfg"
        b_file.write_bytes(b"!" * len(files[b_file.name]))
        result = run("check")
        self.assertEqual(result.returncode, 1)
        self.assertIn("system_b lacks", result.stderr)
        self.assertFalse(list((root / "tmp").iterdir()))
        mountinfo.write_text("1 0 179:13 / /some-alias rw - ext4 ignored rw\n")
        result = run("load")
        self.assertIn("system_a is already mounted", result.stderr)
        self.assertEqual((root / "mounted").read_text(), "")
        self.assertFalse((root / "run/encore/firmware").exists())
        mountinfo.write_text("")
        result = run("load")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((root / "mounted").read_text(), "mmcblk0p13\n")
        output = root / "run/encore/firmware"
        self.assertEqual({p.name: p.read_bytes() for p in output.iterdir()}, files)
        self.assertEqual(list(output.parent.iterdir()), [output])

    def test_base_reaches_applet_install_with_no_path_applets(self):
        # A fresh root has BusyBox but not its applet links. Do not let the
        # host PATH conceal dependencies in the supervisor before base runs.
        bindir = self.root / "bin"
        bindir.mkdir()
        boot = self.root / "boot"
        ready = self.root / "base-ready"
        # Match the stock WLAN file size without using vendor firmware bytes.
        firmware = self.root / "WIFI_RAM_CODE_8163"
        firmware.write_bytes(b"wifi" * 93460)
        installed = self.root / "initialized"
        boot.write_text('#!/bin/sh\nset -eu\n'
                        'for applet in mkdir sleep cat; do\n'
                        '  if command -v "$applet"; then exit 9; fi\n'
                        'done\n'
                        f'"{self.bb}" --install -s "{bindir}"\n'
                        f'mkdir "{installed}"\n'
                        f'cp "{firmware}" "{installed}/"\n'
                        f'echo ready > "{ready}"\n')
        boot.chmod(0o700)
        script = self.root / "service"
        script.write_text((HERE / "runtime-service").read_text()
                          .replace("/bin/busybox.static", self.bb)
                          .replace("export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
                                   "export PATH=" + str(bindir))
                          .replace("/run/encore/services", str(self.root / "services"))
                          .replace("/etc/encore/boot.sh", str(boot)))
        log = self.root / "supervisor.log"
        with log.open("wb") as output:
            guard = subprocess.Popen([self.bb, "sh", str(script), "base"],
                                     stdin=subprocess.DEVNULL, stdout=output, stderr=output)
            try:
                state = self.root / "services/base/exit-status"
                eventually(lambda: state.exists() or guard.poll() is not None)
                self.assertTrue(state.exists(), log.read_text())
                self.assertEqual(state.read_text().strip(), "0")
                self.assertEqual(ready.read_text(), "ready\n")
                self.assertEqual((installed / firmware.name).read_bytes(), firmware.read_bytes())
                self.assertIsNone(guard.poll())
            finally:
                if guard.poll() is None:
                    guard.terminate()
                guard.wait(timeout=3)

    def test_wifi_owner_restores_only_new_saved_config_and_refuses_live_replacement(self):
        base = self.root / "base-ready"
        base.touch()
        (self.root / "wlan0").touch()
        (self.root / "run").mkdir()
        saved = self.root / "saved-wpa.conf"
        live = self.root / "run/wpa_supplicant.conf"
        runner = self.root / "wpa"
        runner.write_text('#!/bin/sh\nprintf "%s\\n" "$@"\ncat "' + str(live) + '"\n')
        runner.chmod(0o700)
        script = self.root / "service"
        script.write_text((HERE / "runtime-service").read_text()
                          .replace("/bin/busybox.static", self.bb)
                          .replace("/run/encore/base-ready", str(base))
                          .replace("/sys/class/net/wlan0", str(self.root / "wlan0"))
                          .replace("/data/encore/wpa_supplicant.conf", str(saved))
                          .replace("/run/encore/wpa_supplicant.conf", str(live))
                          .replace("exec wpa_supplicant", "exec " + str(runner)))
        empty = "ctrl_interface=/run/wpa_supplicant\n"
        config = empty + "update_config=0\nnetwork={\n ssid=74657374\n}\n"
        for mode in ("fresh", "saved", "empty", "occupied"):
            with self.subTest(mode=mode):
                saved.unlink(missing_ok=True)
                live.unlink(missing_ok=True)
                if mode != "fresh":
                    saved.write_text("" if mode == "empty" else config)
                if mode == "occupied":
                    live.write_text("another owner\n")
                result = subprocess.run([self.bb, "sh", str(script), "wifi", "worker"],
                                        capture_output=True, text=True, timeout=3)
                if mode == "occupied":
                    self.assertNotEqual(result.returncode, 0)
                    self.assertEqual(result.stdout, "")
                    self.assertEqual(live.read_text(), "another owner\n")
                else:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    expected = config if mode == "saved" else empty
                    self.assertEqual(live.read_text(), expected)
                    self.assertEqual(live.stat().st_mode & 0o777, 0o600)
                    self.assertEqual(result.stdout, "-D\nnl80211\n-i\nwlan0\n-c\n" + str(live) + "\n" + expected)

    def test_starter_enrolls_and_launches_app_without_requiring_privacy_state(self):
        run = self.root / "run"
        run.mkdir()
        (run / "base-ready").touch()
        (run / "bluetooth-ready").write_text("14\n")
        (run / "udhcpc.pid").write_text("29\n")
        (self.root / "encore-base").write_text("encore-biscuit-arm64-starter-v1\n")
        script = self.root / "service"
        source = (HERE / "runtime-service").read_text().replace("/bin/busybox.static", self.bb)
        for source_path, target in (("/run/encore", run), ("/run/udhcpc.pid", run / "udhcpc.pid"),
                                    ("/etc/encore-base", self.root / "encore-base"),
                                    ("/sys/devices/platform/amz_privacy/privacy_state", self.root / "privacy"),
                                    ("/usr/local/bin/encore-satellite", self.root / "provision"),
                                    ("/usr/local/sbin/slotctl", self.root / "slotctl"),
                                    ("/usr/local/sbin/encore-run", self.root / "app")):
            source = source.replace(source_path, str(target))
        script.write_text(source)
        events = self.root / "events"
        for command, output in (("provision", 'provision "$@"'), ("slotctl", 'slotctl "$@"'), ("app", 'app "$@"')):
            path = self.root / command
            path.write_text(f"#!/bin/sh\necho {output} >> '{events}'\n")
            path.chmod(0o700)

        def worker(name):
            return [self.bb, "sh", str(script), name, "worker"]

        # Bluetooth readiness alone cannot start the app or spend a slot attempt.
        with self.assertRaises(subprocess.TimeoutExpired):
            subprocess.run(worker("app"), capture_output=True, timeout=.2)
        self.assertFalse(events.exists())
        subprocess.run(worker("enrollment"), capture_output=True, timeout=2, check=True)
        self.assertTrue((run / "enrollment-ready").exists())
        self.assertEqual(events.read_text(), "provision --provision-only\n")
        for privacy in (None, "0\n", "unknown\n", "1\n"):
            with self.subTest(privacy=privacy):
                events.unlink(missing_ok=True)
                (run / "app-started").unlink(missing_ok=True)
                (self.root / "privacy").unlink(missing_ok=True)
                if privacy is not None:
                    (self.root / "privacy").write_text(privacy)
                result = subprocess.run(worker("app"), capture_output=True, timeout=2)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertTrue((run / "app-started").exists())
                self.assertEqual(events.read_text(), "slotctl arm\napp\n")

    def test_failed_service_parks_and_never_duplicates_even_after_guard_restart(self):
        runner = self.root / "wmtup"
        runner.write_text('#!/bin/sh\necho run >> "' + str(self.root / 'runs') + '"\nexit 7\n')
        runner.chmod(0o700)
        (self.root / "base-ready").touch()
        script = self.root / "service"
        script.write_text((HERE / "runtime-service").read_text()
                          .replace("/bin/busybox.static", self.bb)
                          .replace("/run/encore/base-ready", str(self.root / "base-ready"))
                          .replace("/run/encore/services", str(self.root / "services"))
                          .replace("/usr/local/bin/wmtup", str(runner)))
        def launch():
            return subprocess.Popen([self.bb, "sh", str(script), "radio"],
                                    stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL)
        first = launch()
        try:
            state = self.root / "services/radio/exit-status"
            eventually(state.exists)
            self.assertEqual(state.read_text().strip(), "7")
            self.assertIsNone(first.poll())
            duplicate = launch()
            self.assertEqual(duplicate.wait(timeout=2), 1)
        finally:
            first.terminate()
            first.wait(timeout=3)
        again = launch()
        try:
            time.sleep(.15)
            self.assertEqual((self.root / "runs").read_text(), "run\n")
            self.assertIsNone(again.poll())
        finally:
            again.terminate()
            again.wait(timeout=3)

    def test_network_manager_starts_after_base_ready_and_retries_with_backoff(self):
        run = self.root / "run"
        run.mkdir()
        runs = self.root / "runs"
        runner = self.root / "network"
        runner.write_text(f'#!/bin/sh\necho run >> "{runs}"\n[ "$(wc -l < "{runs}")" = 2 ] || exit 7\n')
        runner.chmod(0o700)
        script = self.root / "service"
        script.write_text((HERE / "runtime-service").read_text()
                          .replace("/bin/busybox.static", self.bb)
                          .replace("/run/encore", str(run))
                          .replace("/usr/local/sbin/encore-network", str(runner)))
        guard = subprocess.Popen([self.bb, "sh", str(script), "network"],
                                 stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            status = run / "services/network/exit-status"
            eventually((status.parent / "child.pid").exists)
            self.assertFalse(runs.exists())
            (run / "base-ready").touch()
            eventually(lambda: status.exists() and status.read_text().strip() == "7")
            time.sleep(.15)
            self.assertEqual(runs.read_text(), "run\n")
            eventually(lambda: status.read_text().strip() == "0", seconds=8)
            self.assertEqual(runs.read_text(), "run\nrun\n")
            self.assertIsNone(guard.poll())
        finally:
            if guard.poll() is None:
                guard.terminate()
            guard.wait(timeout=3)

    def test_native_dhcp_ready_requires_successful_lease_configuration(self):
        run = self.root / "run"
        run.mkdir()
        (run / "native-ab").touch()
        ready = run / "dhcp-ready"
        hook = (HERE / "dhcp.sh").read_text().replace("/run/encore", str(run))
        hook = hook.replace("/etc/resolv.conf", str(self.root / "resolv.conf"))
        script = self.root / "dhcp-hook"
        script.write_text(hook)
        for name, code in {
            "ifconfig": "exit 0",
            "route": '[ "$1" = add ] && [ "${FAIL_ROUTE:-0}" = 0 ]',
        }.items():
            exe = self.root / name
            exe.write_text("#!/bin/sh\n" + code + "\n")
            exe.chmod(0o700)
        env = {**os.environ, "PATH": f"{self.root}:/usr/bin:/bin", "interface": "wlan0",
               "ip": "192.0.2.2", "subnet": "255.255.255.0", "router": "192.0.2.1"}

        def invoke(event, **overrides):
            return subprocess.run([self.bb, "sh", str(script), event],
                                  capture_output=True, env={**env, **overrides}, timeout=3)

        self.assertEqual(invoke("bound").returncode, 0)
        self.assertEqual(ready.read_text(), f"{os.getpid()}\n")
        self.assertNotEqual(invoke("renew", FAIL_ROUTE="1").returncode, 0)
        self.assertFalse(ready.exists(), "failed route installation left a stale ready marker")
        self.assertEqual(invoke("bound", router="").returncode, 0, "a local-only lease is valid")
        self.assertTrue(ready.exists())
        self.assertEqual(invoke("deconfig").returncode, 0)
        self.assertFalse(ready.exists())

    def test_bluetooth_launcher_preserves_transport_loss_on_cleanup(self):
        for directory in ("run/encore", "data/encore", "dev", "var/lib", "etc"):
            (self.root / directory).mkdir(parents=True)
        for name in ("run/encore/base-ready", "run/encore/bluetooth-ready", "data/encore/machine-id", "dev/stpbt", "dev/vhci"):
            (self.root / name).touch()
        (self.root / "data/encore/bdaddr").write_text("0123456789ab\n")
        for name, body in {
            "mountpoint": "exit 0", "dbus-uuidgen": "exit 0", "chown": "exit 0",
            "dbus-daemon": 'trap "exit 0" TERM; while :; do sleep .05; done',
            "btbridge": 'test "$1" = -stp-nonblocking || exit 4; exit 75',
        }.items():
            command = self.root / name
            command.write_text("#!/bin/sh\n" + body + "\n")
            command.chmod(0o700)
        # Rewrite device paths without rewriting any destination prefixes a
        # second time. No adapter can become ready in this failure case.
        source = (HERE / "bluetooth").read_text().replace("/usr/local/bin/btbridge", "btbridge")
        for path in ("/run/", "/data/", "/var/", "/etc/", "/dev/stpbt", "/dev/vhci"):
            source = source.replace(path, "$FIXTURE" + path)
        env = {**os.environ, "PATH": f"{self.root}:/usr/bin:/bin", "FIXTURE": str(self.root)}
        result = subprocess.run([self.bb, "sh", "-s", "recoverable"], input=source,
                                text=True, capture_output=True, env=env, timeout=5)
        self.assertEqual(result.returncode, 75, result.stderr)
        self.assertFalse((self.root / "run/encore/bluetooth-ready").exists())

    def test_native_recovery_releases_owners_before_starting_a_new_generation(self):
        self.check_native_recovery(next_incident_after=59)

    def test_native_recovery_accepts_a_later_incident(self):
        self.check_native_recovery(next_incident_after=60)

    def test_native_recovery_does_not_interrupt_an_ota_trial(self):
        self.check_native_recovery(next_incident_after=60, ota_trial=True)

    def check_native_recovery(self, next_incident_after, ota_trial=False):
        run, bin_dir = self.root / "run", self.root / "bin"
        run.mkdir()
        bin_dir.mkdir()
        for name in ("base-ready", "native-ab", "enrollment-ready"):
            (run / name).write_text("ready\n")
        base = self.root / "encore-base"
        base.write_text("encore-biscuit-arm64-starter-v1\n")
        wlan = self.root / "wlan0"
        wlan.mkdir()
        index = wlan / "ifindex"
        wpa, ipv4, bt_ready, bt_loss, events, flight = (
            self.root / name for name in ("wpa", "ipv4", "bt-ready", "bt-loss", "events", "flight"))
        lease = run / "dhcp-ready"
        hci, fds = self.root / "bluetooth", self.root / "proc/123/fd"
        hci.mkdir()
        fds.mkdir(parents=True)
        held = fds / "3"
        uptime = self.root / "uptime"
        uptime.write_text("100.00 0.00\n")
        index.write_text("3\n")
        wpa.write_text("wpa_state=COMPLETED\n")
        for name, body in {
            "wpa_cli": f'case "$3" in ping) echo PONG;; status) /bin/cat "{wpa}";; esac',
            "ip": f'test "$2" = addr && test -e "{ipv4}" && echo "    inet 192.0.2.2/24 scope global wlan0"',
            "bluetooth": f'''test "$1" = recoverable || exit 2
read -r n < "{index}"
echo "bt start $n" >> "{events}"
while [ ! -e "{bt_ready}" ]; do /bin/sleep .05; done
echo $$ > "{run / 'bluetooth-ready'}"
while [ ! -e "{bt_loss}.$n" ]; do /bin/sleep .05; done
rm "{run / 'bluetooth-ready'}"
exit 75''',
            "udhcpc": f'''read -r n < "{index}"
echo $$ > "{self.root / 'udhcpc.pid'}"
trap 'echo "dhcp stop $n" >> "{events}"; exit 0' TERM
echo "dhcp start $n" >> "{events}"
while :; do /bin/sleep .05; done''',
            "app": f'''read -r n < "{index}"
echo "app start $n" >> "{events}"
echo $$ > "{run / 'ready'}"
trap 'echo "app stop $n" >> "{events}"; exit 0' TERM
while :; do /bin/sleep .05; done''',
        }.items():
            script = bin_dir / name
            script.write_text("#!/bin/sh\n" + body + "\n")
            script.chmod(0o700)
        source = (HERE / "runtime-service").read_text().replace("/bin/busybox.static", self.bb)
        for old, new in (
            ("export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
             f"export PATH={bin_dir}:/usr/bin:/bin"),
            ("/run/encore", run), ("/run/udhcpc.pid", self.root / "udhcpc.pid"),
            ("/etc/encore-base", base), ("/sys/class/net/wlan0", wlan),
            ("/sys/class/bluetooth", hci), ("/proc/[0-9]*/fd", self.root / "proc/[0-9]*/fd"),
            ("/proc/uptime", uptime),
            ("> /dev/kmsg", f'>> "{flight}"'),
            ("/usr/local/sbin/encore-bluetooth", bin_dir / "bluetooth"),
            ("/usr/local/sbin/encore-run", bin_dir / "app"),
        ):
            source = source.replace(old, str(new))
        script = self.root / "service"
        script.write_text(source)
        with (self.root / "supervisor.log").open("wb") as output:
            guard = subprocess.Popen([self.bb, "sh", str(script), "recovery"], stdout=output, stderr=output)
            try:
                # An enrolled boot can already have a DHCP owner while BlueZ is still starting.
                eventually(lambda: events.exists() and "dhcp start 3\n" in events.read_text())
                time.sleep(1.1)  # Give the coordinator a poll to record a premature app exit.
                self.assertFalse((run / "services/app/exit-status").exists())
                self.assertNotIn("app start 3\n", events.read_text())
                bt_ready.touch()
                eventually(lambda: events.exists() and "app start 3\n" in events.read_text())
                wpa.write_text("wpa_state=SCANNING\n")
                bt_ready.unlink()
                held.symlink_to("/dev/stpbt")
                (hci / "hci0").mkdir()
                index.write_text("4\n")
                time.sleep(1.1)  # Even if wlan0 is replaced, a live bridge is left alone.
                self.assertFalse(flight.exists())
                self.assertNotIn("start 4", events.read_text())
                Path(f"{bt_loss}.3").touch()
                eventually(lambda: flight.exists() and "step=bluetooth_release result=started" in flight.read_text())
                (hci / "hci0").rmdir()
                time.sleep(1.1)  # Even after hci0 goes away, an old FD blocks reopening.
                self.assertNotIn("step=bluetooth_release result=ok", flight.read_text())
                self.assertNotIn("start 4", events.read_text())
                held.unlink()
                eventually(lambda: "step=wlan_reassociate result=started" in flight.read_text())
                self.assertNotIn("stop 3", events.read_text())
                wpa.write_text("wpa_state=COMPLETED\n")
                eventually(lambda: "bt start 4\n" in events.read_text() and "dhcp start 4\n" in events.read_text())
                order = events.read_text().splitlines()
                for old in ("app stop 3", "dhcp stop 3"):
                    for new in ("bt start 4", "dhcp start 4"):
                        self.assertLess(order.index(old), order.index(new))
                ipv4.touch()
                dhcp_pid = (self.root / "udhcpc.pid").read_text()
                lease.write_text(dhcp_pid)
                time.sleep(1.1)
                self.assertNotIn("app start 4", events.read_text())
                lease.write_text("1\n")  # stale owner, even with a global address
                bt_ready.touch()
                eventually(lambda: "step=dhcp_acquire result=started" in flight.read_text())
                self.assertNotIn("app start 4", events.read_text())
                lease.write_text(dhcp_pid)
                eventually(lambda: "step=local_services result=ok" in flight.read_text())
                self.assertEqual(events.read_text().count("app start 4\n"), 1)
                self.assertIn("id=1 step=app_start result=ok elapsed_s=", flight.read_text())

                if ota_trial:
                    (run / "native-watchdog-armed").touch()
                uptime.write_text(f"{100 + next_incident_after}.00 0.00\n")
                index.write_text("5\n")
                Path(f"{bt_loss}.4").touch()
                if not ota_trial and next_incident_after == 60:
                    eventually(lambda: "bt start 5\n" in events.read_text())
                    self.assertIn("id=2 step=workers_stop result=ok", flight.read_text())
                    return
                eventually(lambda: "id=2 step=local_services result=blocked" in flight.read_text())
                self.assertNotIn("id=2 step=bluetooth_release", flight.read_text())
                if ota_trial:
                    (run / "native-watchdog-armed").unlink()
                else:
                    self.assertIn("id=2 step=cooldown result=blocked", flight.read_text())
                    uptime.write_text("161.00 0.00\n")
                time.sleep(1.1)  # Do not replay a rejected incident after the guard clears.
                self.assertNotIn("start 5", events.read_text())
            finally:
                if guard.poll() is None:
                    guard.terminate()
                guard.wait(timeout=3)

    def test_stubborn_peripheral_does_not_hold_service_guard_shutdown(self):
        runner = self.root / "wmtup"
        runner.write_text("#!/bin/sh\ntrap '' TERM\nwhile :; do sleep 1; done\n")
        runner.chmod(0o700)
        (self.root / "base-ready").touch()
        script = self.root / "service"
        script.write_text((HERE / "runtime-service").read_text()
                          .replace("/bin/busybox.static", self.bb)
                          .replace("/run/encore/base-ready", str(self.root / "base-ready"))
                          .replace("/run/encore/services", str(self.root / "services"))
                          .replace("/usr/local/bin/wmtup", str(runner)))
        guard = subprocess.Popen([self.bb, "sh", str(script), "radio"],
                                 stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                 stderr=subprocess.DEVNULL)
        child = None
        try:
            path = self.root / "services/radio/child.pid"
            eventually(lambda: path.exists() and path.read_text().strip())
            child = int(path.read_text())
            eventually(lambda: os.getpgid(child) == child)
            guard.terminate()
            self.assertEqual(guard.wait(timeout=2.5), 0)
        finally:
            if guard.poll() is None:
                guard.kill()
                guard.wait(timeout=2)
            if child is not None:
                try:
                    os.killpg(child, signal.SIGKILL)
                except ProcessLookupError:
                    pass

    def test_controlling_tty_script_shell_executes_frames_and_interrupts(self):
        master, slave = pty.openpty()
        self.addCleanup(os.close, master)
        # The tool host may inherit SIGINT ignored; PID1 children do not.
        def signals():
            signal.signal(signal.SIGINT, signal.SIG_DFL)
            signal.signal(signal.SIGQUIT, signal.SIG_DFL)
        child = subprocess.Popen([self.bb, "setsid", "-c", self.bb, "sh", "/proc/self/fd/0"],
                                 stdin=slave, stdout=slave, stderr=slave, preexec_fn=signals)
        os.close(slave)
        try:
            # Octal framing ensures terminal input echo cannot fake success.
            os.write(master, b"printf '\\106\\122\\101\\115\\105\\n'\n")
            data = b""
            end = time.monotonic() + 3
            while b"FRAME\r\n" not in data and time.monotonic() < end:
                if select.select([master], [], [], .1)[0]:
                    data += os.read(master, 4096)
            self.assertIn(b"FRAME\r\n", data)
            self.assertNotIn(b"\x1b[6n", data)
            os.write(master, b"/usr/bin/sleep 30\n")
            time.sleep(.15)
            os.write(master, b"\x03")
            self.assertEqual(child.wait(timeout=2), -signal.SIGINT)
        finally:
            if child.poll() is None:
                os.killpg(child.pid, signal.SIGKILL)
                child.wait(timeout=2)


if __name__ == "__main__":
    unittest.main()
