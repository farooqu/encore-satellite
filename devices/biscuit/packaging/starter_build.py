"""Assemble the held Encore starter and matching runtime archive."""

import argparse
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import zipfile

from arm64_assemble import HERE, ROOT, boot_image, initramfs, repack, sha
from package import legacy_ssh_member, load_sendspin
from rootfs import arm64_bluetooth
from starter_install import BASE_SHA, CA_SHA, DTB_SHA, FORMAT, IMAGE_SHA, boot_compatibility, load_bundle, native_identity, starter_version

SENDSPIN = ROOT / "platforms/linuxsendspin"
SENDSPIN_LICENSES = "usr/share/licenses/encore/sendspin/"


def debug_ssh_enabled(native, version):
    return native and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+-dev\.[0-9]+", version) is not None


def native_payloads(output, image, dtb, header, busybox, fpga, runtime, verifier, core, revision, lock_sha):
    # Compatibility describes the on-disk protocol. Kernel and DTB remain
    # replaceable payloads and are deliberately not part of this identity.
    identity = native_identity(core, revision)
    members = {"rootfs.tar.gz": runtime}
    for slot in ("a", "b"):
        ramdisk = initramfs(busybox, sha(runtime), fpga, native=(slot, identity, verifier))
        members[f"boot_{slot}.img"] = boot_image(header, image, dtb, ramdisk)
    # The OTA uses its signed feed as its envelope. The first-install seed has
    # its own manifest (and cannot be treated as a signed release by itself).
    seed = {**identity, "input_lock_sha256": lock_sha, "kernel_image_sha256": sha(image),
            "dtb_sha256": sha(dtb), "files": {name: sha(data) for name, data in members.items()}}
    for name, files in (("native-ota.zip", members),
                        ("native-seed.zip", {"manifest.json": json.dumps(seed, sort_keys=True).encode(),
                                             "header.bin": header, **members})):
        with zipfile.ZipFile(output / name, "x") as out:
            for file, data in files.items():
                out.writestr(zipfile.ZipInfo(file), data)


def starter_rootfs(base, binaries, version=None, ca=None, *, locked=False, sendspin=None, display=None, debug_ssh=False):
    files = {
        **{"usr/local/bin/" + name: (data, 0o755) for name, data in binaries.items()},
        "etc/encore-base": ((FORMAT + "\n").encode(), 0o644),
        # BlueZ scan timing is in 0.625 ms units: 20 ms every 100 ms in either mode.
        "etc/bluetooth/main.conf": (b"[LE]\nScanIntervalDiscovery=160\nScanWindowDiscovery=32\n"
                                    b"ScanIntervalAdvMonitor=160\nScanWindowAdvMonitor=32\n", 0o644),
    }
    if sendspin is not None:
        record, artifacts = sendspin
        files["usr/local/bin/encore-sendspin"] = (artifacts["encore-sendspin"], 0o755)
        files["etc/encore-sendspin.json"] = (json.dumps(record, sort_keys=True).encode(), 0o644)
        files[SENDSPIN_LICENSES + "dependencies.lock.json"] = ((SENDSPIN / "dependencies.lock.json").read_bytes(), 0o644)
        for name, data in sorted(artifacts.items()):
            if name.startswith("notices/"):
                files[SENDSPIN_LICENSES + name.removeprefix("notices/")] = (data, 0o644)
    if version is not None:
        files["etc/encore-arm64-version"] = ((version + "\n").encode(), 0o644)
        files["etc/ssl/certs/ca-certificates.crt"] = (ca, 0o644)
    if display:
        files["etc/encore-display-version"] = ((display + "\n").encode(), 0o644)
    if locked:
        files["sbin/init"] = ((HERE / "arm64-probe-init").read_bytes(), 0o755)
    files["usr/local/sbin/encore-bluetooth"] = (arm64_bluetooth(), 0o755)
    for source, target in (("runtime-service", "runtime-service"), ("stock-firmware", "encore-stock-firmware"),
                           ("usb-rescue", "usb-rescue"), ("run", "encore-run"),
                           ("slotctl", "slotctl"), ("health", "encore-health"),
                           ("network", "encore-network"), ("firewall", "encore-firewall")):
        files["usr/local/sbin/" + target] = ((HERE / source).read_bytes(), 0o755)
    if debug_ssh:
        # IPv4 only, through wlan0. The app opens no listener until an encrypted action.
        path = "usr/local/sbin/encore-firewall"
        firewall = files[path][0]
        files[path] = (firewall.replace(b'if [ "$1" = 4 ]; then\n    cat <<\'EOF\'\n',
                                       b'if [ "$1" = 4 ]; then\n    cat <<\'EOF\'\n'
                                       b'-A INPUT -i wlan0 -p tcp --dport 22 -j ACCEPT\n', 1), 0o755)
    files["etc/encore/dhcp.sh"] = ((HERE / "dhcp.sh").read_bytes(), 0o755)
    startup = (HERE / "arm64-boot.sh").read_text().split('/usr/local/bin/wmtup -patches', 1)[0]
    startup = startup.replace('mount -t tmpfs -o mode=0700,size=16m tmpfs /data',
                              '''mount -t ext4 -o noatime,nosuid,nodev,noexec /dev/mmcblk0p16 /data
test ! -L /data/encore
test "$(stat -c '%u:%a' /data/encore)" = 0:700
test -s /data/encore/config.json && test ! -L /data/encore/config.json &&
  test "$(stat -c '%u:%a' /data/encore/config.json)" = 0:600 || exit 1
key=/data/encore/noise.psk
if test -e "$key" || test -L "$key"; then
  test ! -L "$key" && test -f "$key" && test -s "$key" &&
    test "$(stat -c '%u:%a' "$key")" = 0:600 || exit 1
fi''')
    startup = startup.replace('fw=/store/encore/firmware',
                              '/usr/local/sbin/encore-stock-firmware load\nfw=/run/encore/firmware')
    files["etc/encore/boot.sh"] = ((startup + "touch /run/encore/base-ready\n").encode(), 0o755)
    inittab = "::respawn:/usr/local/sbin/usb-rescue\n"
    for service in ("base", "radio", "wifi", "time-sync", "recovery", "network", "enrollment", "health", "diagnostics"):
        inittab += f"::respawn:/usr/local/sbin/runtime-service {service}\n"
    files["etc/inittab"] = (inittab.encode(), 0o644)
    # Drop the private diagnostic overlay, including any old ARMv7 companion;
    # only the verified AArch64 replacement enters the current package.
    discard = {"etc/encore/runtime-config.json", "etc/encore/usb-consoles", "usr/local/bin/pcm-silence-check",
               "usr/local/bin/hwprobe", "usr/local/bin/encore-diagnostic",
               "usr/local/sbin/arm64-hardware-probe", "usr/local/sbin/usb-console",
               "usr/local/bin/encore-sendspin", "etc/encore-sendspin.json", SENDSPIN_LICENSES.rstrip("/")}
    clean = io.BytesIO()
    with tarfile.open(fileobj=io.BytesIO(base), mode="r:gz") as src, tarfile.open(fileobj=clean, mode="w") as dst:
        for member in src:
            member.name = member.name.removeprefix("./").rstrip("/")
            # Regenerate the PAX path too, or it overrides the normalized name.
            member.pax_headers.pop("path", None)
            if (member.name not in discard and not legacy_ssh_member(member.name)
                    and not member.name.startswith(SENDSPIN_LICENSES)):
                dst.addfile(member, src.extractfile(member) if member.isfile() else None)
    return repack(clean.getvalue(), files)


def source_hashes():
    paths = {p for directory in ("devices/biscuit", "platforms", "core", "backends", "internal", "cmd/btbridge")
             for p in (ROOT / directory).rglob("*.go")}
    paths.update(p for p in HERE.iterdir() if p.is_file())
    paths.update([SENDSPIN / "build.py", SENDSPIN / "dependencies.lock.json"])
    paths.update(p for p in (SENDSPIN / "native").rglob("*") if p.is_file())
    paths.update((ROOT / "go.mod", ROOT / "go.sum"))
    return {str(p.relative_to(ROOT)): sha(p.read_bytes()) for p in sorted(paths)}


def build_sendspin(output, jobs):
    subprocess.run([HERE / "sendspin.sh", "--target", "arm64", "--out", output,
                    "--jobs", str(jobs)], cwd=ROOT, check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sealed-base", type=Path, required=True)
    parser.add_argument("--revision", type=int, required=True)
    parser.add_argument("--core-version", required=True, help="complete core SemVer, including prerelease when applicable")
    parser.add_argument("--display-version", help="public product label embedded in the verified runtime")
    parser.add_argument("--ca-bundle", type=Path, required=True, help="pinned Alpine Mozilla CA bundle")
    parser.add_argument("--output", type=Path, required=True, help="new private build directory")
    parser.add_argument("--sendspin-directory", type=Path, help="use an existing locked ARM64 companion build instead of building it")
    parser.add_argument("--input-lock-sha256", help="digest from the same-commit external-input builder")
    parser.add_argument("--native-payloads", action="store_true", help="also produce unsigned native A/B seed and OTA candidates")
    args = parser.parse_args()
    if args.native_payloads and not args.input_lock_sha256:
        parser.error("native A/B requires the same-commit external-input build")
    debug_ssh = debug_ssh_enabled(args.native_payloads, args.display_version or args.core_version)
    version = starter_version(args.core_version, args.revision)
    ca = args.ca_bundle.read_bytes()
    if sha(ca) != CA_SHA:
        parser.error("expected the pinned Alpine ca-certificates-bundle")
    base_dir = args.sealed_base
    base, image, dtb, header = ((base_dir / name).read_bytes() for name in
                                 ("rootfs.tar.gz", "Image", "biscuit-arm64-probe.dtb", "audited-header.bin"))
    if not args.input_lock_sha256 and (sha(base), sha(image), sha(dtb)) != (BASE_SHA, IMAGE_SHA, DTB_SHA):
        parser.error("starter requires the exact retained audiofix1 rootfs and stpfix1 Image/DTB")
    with tarfile.open(fileobj=io.BytesIO(base), mode="r:gz") as archive:
        busybox = archive.extractfile("bin/busybox.static").read()
        fpga = archive.extractfile("lib/firmware/i2s_to_spi_v34.bin").read()
        alpine = archive.extractfile("etc/alpine-release").read().decode().strip()

    sources = source_hashes()
    output = args.output.resolve()
    output.mkdir(mode=0o700, parents=True)
    sendspin_directory = args.sendspin_directory
    if sendspin_directory is None:
        sendspin_directory = output / "sendspin"
        build_sendspin(sendspin_directory, 4)
    sendspin = load_sendspin(sendspin_directory, target="arm64")
    env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH="arm64")
    binaries = {}
    for name, package in (("encore-satellite", "./devices/biscuit/cmd/encore-satellite"),
                          ("wmtup", "./devices/biscuit/cmd/wmtup"), ("btbridge", "./cmd/btbridge")):
        path = output / name
        tags = ["-tags=biscuitdevssh"] if debug_ssh and name == "encore-satellite" else []
        subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", *tags, "-o", str(path), package],
                       cwd=ROOT, env=env, check=True)
        binaries[name] = path.read_bytes()
    verifier = output / "arm64-verify"
    subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-o", str(verifier),
                    "./devices/biscuit/cmd/arm64-verify"], cwd=ROOT, env=env, check=True)
    binaries["arm64-verify"] = verifier.read_bytes()
    rootfs = starter_rootfs(base, binaries, version, ca, locked=bool(args.input_lock_sha256), sendspin=sendspin,
                            display=args.display_version, debug_ssh=debug_ssh)
    compatibility = boot_compatibility(image, dtb) if args.input_lock_sha256 else BASE_SHA
    signed = (args.core_version, args.revision, binaries["arm64-verify"])
    if args.input_lock_sha256:
        signed += (compatibility,)
    ramdisk = initramfs(busybox, sha(rootfs), fpga, starter=True,
                        signed=signed, recovery_rearm=True)
    recovery = boot_image(header, image, dtb, ramdisk)
    if any(sha((ROOT / path).read_bytes()) != digest for path, digest in sources.items()):
        raise RuntimeError("source changed during starter assembly")

    members = {"rootfs.tar.gz": rootfs, "recovery.img": recovery, "header.bin": header}
    manifest = {"format": FORMAT, "backend": "incubator", "package_revision": args.revision,
                "core_version": args.core_version,
                "api_key_provisioning": True,
                "recovery_rearm": True,
                "architecture": "aarch64", "distribution": "Alpine " + alpine, "release": False,
                "retained_base_sha256": compatibility, "kernel_image_sha256": sha(image), "dtb_sha256": sha(dtb),
                "go": subprocess.check_output(["go", "version"], text=True).strip(), "sources": sources,
                "files": {name: sha(data) for name, data in members.items()}}
    if args.input_lock_sha256:
        manifest["input_lock_sha256"] = args.input_lock_sha256
    bundle = output / "starter.zip"
    with zipfile.ZipFile(bundle, "x") as out:
        for name, data in {"manifest.json": json.dumps(manifest, sort_keys=True).encode(), **members}.items():
            out.writestr(zipfile.ZipInfo(name), data)
    digest = sha(bundle.read_bytes())
    _, verified_rootfs, _ = load_bundle(bundle, digest)
    runtime = output / "rootfs.tar.gz"
    runtime.write_bytes(verified_rootfs)
    if args.native_payloads:
        native_payloads(output, image, dtb, header, busybox, fpga, verified_rootfs,
                        binaries["arm64-verify"], args.core_version, args.revision, args.input_lock_sha256)
    print(f"{digest}  {bundle}")
    print(f"{sha(verified_rootfs)}  {runtime}")


if __name__ == "__main__":
    main()
