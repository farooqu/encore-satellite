# Biscuit Linux 6.1 / AArch64

New Biscuit builds use Linux 6.1 and native AArch64 Alpine and Go binaries.
The development starter below is the supported local package format; neither
historical ARMv7 packages nor RAM-root trial artifacts are install inputs.

## Signed native A/B pilot

For the one-command installer and its unlocked Biscuit TWRP prerequisite,
see [One-command clean install](../INSTALL.md#one-command-clean-install-from-recovery).
The lower-level manual installer below does not wipe for you.

Use the `biscuit-native-signed` candidate directory from the
[GitHub signing workflow](../../../release/publishing.md#biscuit-native-ab-github-signing),
not the unsigned seed or the OTA ZIP by itself. From the candidate's exact
source checkout, with the unit in reviewed Biscuit TWRP via fastboot, run
`python3 devices/biscuit/packaging/install.py install-native` with `--serial`,
`--candidate`, `--receipt-sha256`, `--public-key`, `--twrp-sha256`, and a new
private `--backup-dir`. The default checks the signed bytes and device layout
without writing. Before `--apply`, follow the [manual steps to back up and
clear cache and userdata](../MANUAL-INSTALL.md#3-clear-cache-and-userdata-in-recovery).
The installer checks for leftover Encore state; it doesn't wipe it for you.
Use OTA to keep your existing setup.

Direct provisioning or clean reinstallation replaces both Encore slots with
the selected version, so the device cannot fall back to stale software against
the newly provisioned state. An OTA writes only the inactive slot and keeps
the previous confirmed generation available as a fallback if the new slot
fails its boot or health trial.

Apply stages both seed boot images and runtimes, verifies the two boot-store
readbacks, and selects A. It backs up boot A, boot B, recovery and MISC before
writes; it leaves recovery and stock system partitions unchanged and does not
reboot. If apply is interrupted, stay in recovery and inspect the backups
instead of retrying over the partial install. The hardware owner controls
fastboot entry and the first normal boot. Set up [Wi-Fi](#wi-fi-at-install-time),
then enroll with Voice Incubator and Home Assistant ESPHome. To verify OTA
without mute, start from a build that supports it, leave the microphone unmuted,
and request the next signed update in Home Assistant. Verify the confirmed slot
and version and that mute is unchanged before any fastboot round trip.
For read-only verification, never use `set_active`, `flash`, or `erase`; a normal
reboot into a *pending* slot can consume a boot attempt.

Native OTA confirmation checks whether the new boot remains manageable, not
whether it can hear or speak. After base startup, the Dot checks Wi-Fi
association and calls a dedicated read-only action on its encrypted ESPHome
API using the saved pairing key. The action bypasses audio and requires a
valid local update revision record; every sample over 30 seconds must report
the running firmware version. This does not prove LAN access from another
host, HA reconnect, release feed access, a new download, or voice. If the
voice runtime exits with an error, a paired native
installation serves Wi-Fi and firmware controls on the same authenticated API,
without advertising audio controls. A runtime stuck before it opens that API
can still fail the trial. The watchdog deadline is unchanged. Qualify HA and
voice separately before Stable promotion.

## Stock radio firmware

Encore does not redistribute the stock radio files. Preflight verifies the
size and SHA-256 of all four files on **both** stock system slots; Encore
copies the verified `system_a` files into RAM at boot. The required set is
`WIFI_RAM_CODE_8163` (Wi-Fi), `ROMv2_lm_patch_1_0_hdr.bin` and
`ROMv2_lm_patch_1_1_hdr.bin` (MediaTek combo-radio ROM patches), and
`WMT_SOC.cfg` (radio configuration). See [the file pins](stock-firmware).

**Oldest verified match:** Fire OS **6.5.6.1 (`NS6561/4929`;
software version `9698492804`)**. Use the numeric software version as a guide,
not a dotted-version comparison: Fire OS 6.4.6.6 (`NS6466/6302`, software
version `11712110212`) has a lower-looking label but also matches. A numeric
version is not an install gate; both stock slots must pass the file check.

We compared the reconstructed stock `system` partitions of all 51 Biscuit OTAs
in this [firmware catalog snapshot](https://github.com/FTVDB/FTVDB/blob/5f2c607b942045601c79b689f8a2d8c6486cb581/database/firmware/com.amazon.biscuit.android.os.json).
The ranges below describe the surveyed builds, in numeric software version order.

| Surveyed builds | Count | Radio files compared with Encore's pins |
| --- | ---: | --- |
| Fire OS 5 | 10 | Both ROM patches differ on every build. The Wi-Fi file matches on 4 builds; the config matches on all 10. |
| `NS6555/4310` through `NS6560/4781` | 11 | Wi-Fi and config match; both ROM patches differ. |
| `NS6561/4929` through `NS65751/8888` (Fire OS 6.5.7.5.1) | 30 | All four files match on every build. |

This offline comparison establishes radio file compatibility only. It does not
qualify a build for Amonet unlocking or verify a full Encore install on it.

## Private persistent ARM64 starter

```sh
make biscuit-package BISCUIT_SEALED_BASE=/path/to/starter-inputs \
  BISCUIT_CA_BUNDLE=/path/to/ca-certificates.crt \
  BISCUIT_CORE_VERSION="$REVIEWED_VERSION" BISCUIT_REVISION="$UNUSED_REVISION"
```

This writes a new `build/biscuit/encore-biscuit-$UNUSED_REVISION/starter.zip`.
Use a complete SemVer and a positive, previously unused package revision for a
candidate. For main-based public dev identities, see the
[publishing runbook](../../../release/publishing.md#biscuit-arm64-public-dev-starter).
Put the retained audiofix1 `rootfs.tar.gz` and `audited-header.bin` and the
`6.1.178-encore-biscuit-arm64-stpfix1` `Image` and `biscuit-arm64-probe.dtb`
in that directory. The starter reuses the pinned AArch64 Alpine 3.22.8 packages
and FPGA firmware, and builds the current Encore runtime with the in-place
BlueZ advertisement update. These two Bluetooth fixes passed Chrome enrollment
on the supervised RAM-root test; that does not qualify the persistent starter.
The exact retained input/header policy is not a general loader compatibility
claim. Packaging does not contact a device or enable OTA.

The current starter and native A/B OTA rootfs include the static AArch64
Sendspin companion at `/usr/local/bin/encore-sendspin`. The starter builds it
from the [pinned SDK and Zig toolchain](../../../platforms/linuxsendspin/README.md)
on Linux x86-64; it needs Git, CMake, Ninja and `readelf` as well as Python and
Go. A standalone build leaves the matching redistribution kit in `sendspin/`
beside the starter ZIP. The rootfs includes provenance and license notices but
not the source archive. Release builds retain that archive separately in
`alpine-go-source.tar.gz`; keep it with the release for distribution.

**Before installing Encore:** Start with an Echo Dot (2nd gen, `biscuit`) on
stock Fire OS, with both `system_a` and `system_b` intact and containing the
[supported radio files](#stock-radio-firmware). Prepare the Dot with
the upstream [Amonet Biscuit project](https://xdaforums.com/t/unlock-root-twrp-unbrick-amazon-echo-dot-2nd-gen-2016-biscuit.4761416/),
then boot its Biscuit TWRP and verify root ADB. Encore does not bundle Amonet
or TWRP, and Techo5 is not a prerequisite. The bench test established a
working recovery on one unlocked unit, not compatibility with every upstream
release or stock bootloader. Qualify the exact recovery, firmware extraction
and rollback on a stock-origin unit before publishing install instructions.

From the checkout root with the Dot in TWRP, run
`python3 devices/biscuit/packaging/install.py install` with the exact ADB serial, `--bundle`,
`--sha256`, an independently verified full `--twrp-sha256`, a private new
`--backup-dir`. Preflight briefly mounts each stock system partition read-only,
without journal replay, and verifies the complete four-file Wi-Fi/Bluetooth set
by size and SHA-256. Leave those partitions unmounted in TWRP before running it.
This is not a hash check of the entire Fire OS image. Preflight makes no
persistent writes, exports no firmware bytes and does not read credentials.
On the bench Dot both stock slots matched this set under `system/vendor/firmware`
inside the mounted partition; root-level `vendor` and `etc` symlinks are not
followed. The bench check ran from Encore recovery, not the TWRP installer.
Only proceed with a coordinated, explicitly approved `--apply --allow-development`
after verifying both real ext4 partitions and the recovery return path. Keep the
private backup directory off the device: it contains the verified full recovery
and MISC backup. Installation requires the Encore paths to be
absent and does not modify unrelated data. It publishes the format selector
after full p12 read-back, then leaves the device in recovery without changing
MISC or rebooting. After an interruption, inspect the retained backups and
pending state; do not automatically rerun the install.

Fastboot is the demonstrated recovery entry point on the unlocked bench unit:
it can flash and select recovery. `fastboot boot` without flashing has not been
verified. A TWRP-free installer would still need a booted rescue environment
to verify/mount ext4, stage the files and verify full partition read-back.

### Recovery routing on normal restart and power-on

The loader consumes `boot-recovery` before entering p12. New starters marked
`recovery_rearm` still need one explicit first recovery boot. After verifying and
unpacking a bootable rootfs, and before spending an update trial, recovery
re-arms only the first 32 bytes of MISC (p8) if they are all zero. It leaves an
already correct command alone. An unexpected command, invalid device, or failed
read, write, checked device flush or read-back stops in USB rescue. It never writes p13/p14
(`system_a`/`system_b`); the stock firmware checks and read-only mounts are
unchanged. Probes and older bundles without the marker do not re-arm MISC.

The re-arm covers the next ordinary reboot or power cycle after it completes.
It does not cover a power cut after the loader consumes the command but before
recovery writes it back. A successful explicit recovery boot does not qualify
ordinary or cold boot. Verify both routes separately on the exact hardware.

Do not run the fresh installer to add routing to an enrolled starter. For an
existing R22 installation, review a separate recovery-only payload that retains
the original R22 seed digest, signed-slot verifier and version floor. Verify the
specific unit, current full p12/MISC, slot state and independent fastboot/TWRP
return route; keep private rollback copies of p12 and MISC. Obtain separate
approval for the exact p12 payload, the bounded MISC re-arm on first recovery
boot, and ordinary/cold boot tests. Preserve p15 and p16, including enrollment.
On failure stop rather than repeating the flash or wiping state. Roll back the
verified prior p12 and exact prior command field under separate authorization;
do not restore the full MISC partition over potentially changed slot metadata.

The first boot checks the published selector and embedded rootfs digest before
starting the RAM root. Upgrade-capable starters also authenticate a later
slot's `release.jws` using the public root embedded in recovery and check that
its exact archive matches the signed digest and size. If the active slot is
ineligible or invalid, recovery tries the other slot. It stays in USB rescue
if neither slot qualifies. Older starters without `core_version` in the
manifest only accept their one embedded archive and do not support this updater.
p16 stores only the new installation's state, which USB rescue does not depend
on. On each boot, Encore reads only `system_a`, verifies and copies the radio
files to RAM, then unmounts stock. There is no persistent duplicate, and neither
Encore slot writes either stock system partition. If import fails, base and
radios stay unavailable; USB rescue and `/run/encore/base.log` remain available.
After `base-ready`, radio and networking start automatically. On a fresh
install without saved Wi-Fi, Improv requires the physical Action button to
authorize setup; otherwise the starter joins the saved network. After saving
Wi-Fi, Improv leaves the result readable briefly, stops serving setup, and
disconnects the provisioning client if it is still connected. The app still
validates Bluetooth before accepting Action for Home Assistant pairing. It
starts regardless of the physical privacy state. The microphone
stays off while muted or while the state is unreadable; capture starts or
resumes only after the driver confirms it is unmuted. The slots start `held`,
not `good`; app startup spends an attempt and only stable app readiness can
commit a slot. App readiness does not require an active microphone: capture
may be safely disabled by privacy. Failed health leaves USB available without
rebooting. Persistent enrollment and runtime acceptance still require hardware
verification.

To check the first-boot handoff on hardware, start with neither saved Wi-Fi nor
an ESPHome key. Use a BLE client that reads the Improv result but leaves its
connection open. Without rebooting or disconnecting the client yourself, check
for a live `/run/encore/ready` PID, then press Action and add the device to Home
Assistant. Verify the encrypted ESPHome API reconnects on TCP 6053 and the
Incubator service is listening on TCP 6055 on that same boot.

### Wi-Fi at install time

To skip BLE/Improv Wi-Fi onboarding, add `--wifi-ssid "Your Network"` to
either `install` or `install-native`. With `--apply`, the installer prompts
for the WPA2-Personal passphrase without echoing it. Do not put the passphrase
on the command line. The installer stores only the derived Wi-Fi key in a
private configuration file on the Dot, and Encore uses it on first boot.
Read-only preflight does not prompt or verify network connectivity. Double-check
the credentials: if the Dot can't join, saved Wi-Fi settings prevent Improv from
starting automatically. Omit the flag to use the usual Improv setup. Home
Assistant pairing is separate.

### Add the ESPHome controls to Home Assistant

After Wi-Fi enrollment and app startup, press **Action again**, preferably with
physical privacy muted. Then add the discovered Encore device under Home
Assistant **Settings → Devices & services** (or add ESPHome by IP, TCP 6053).
Home Assistant Core 2026.10.4 generates the permanent key and transmits it via
zero-PSK Noise. Encore saves it privately to `/data/encore/noise.psk` and closes
setup. No key file or copy/paste is needed. If two minutes pass without a key,
press Action again to retry. This is independent of Improv Wi-Fi setup and does
not unmute the microphone. If the controls do not appear after the key handoff,
reload the ESPHome integration in Home Assistant so it reconnects with its saved key.

New installs start with **Bluetooth proxy** enabled. The Home Assistant switch
can still turn it off without disabling Improv Wi-Fi setup.

Pair only on a trusted LAN: the zero-PSK exchange protects the key from passive
sniffing, not active impersonation. While the window is open, a reachable client
could claim the device. HA versions without zero-PSK provisioning cannot pair
this way; Encore refuses a plaintext key push. Existing keys (including those on
older starter builds) stay in use and never open the pairing window. If HA loses
the key or the success reply is lost after Encore saves it, use the private USB
rescue console for manual recovery; don't delete the key as part of an update.

### Verify upgrade support offline before installation

Build the upgrade-capable starter with `starter_build.py --core-version` and
`--ca-bundle`. The CA input is `etc/ssl/certs/ca-certificates.crt` from Alpine
v3.22 `ca-certificates-bundle-20261020-r0.apk`; the builder pins its SHA-256.
The initial archive is trusted by the pinned private installer and recovery
digest; later archives must have an Echo Dot Ed25519 signature. The legacy
ARMv7 updater cannot update this slot layout.

The default ARM64 feed is `biscuit-arm64/incubator/stable.jws` below the Encore
Pages base. Starting with a recovery verifier that supports both channels, you
can select Dev in Home Assistant; the Dot remembers the choice across reboots.
Changing back to Stable does not downgrade a Dev install. A newer compatible
Stable release must be available. An older recovery verifier stays Stable-only.
See [release publishing](../../../release/publishing.md) for signing and
retaining the exact runtime archive from the starter ZIP and selecting it on a
feed. Production feed activation is separate from a build or fresh install.

Before approving the initial private install, implement and review the upgrade
path and verify it offline with two different signed versions. Check package
identity, a monotonic Biscuit revision ledger and authenticated feed/package
verification using the existing Echo Dot Ed25519 public root. No channel
enrollment is required to check Stable. Until a compatible signed public
release is available there is nothing to install. Test
the ESPHome state in Home Assistant: a blank latest version can falsely show an
available update. When there's no verified offer, report the installed version
as the latest version and keep check errors separate from availability.
Checking for an update never installs it; installation requires an explicit
firmware update request from Home Assistant's ESPHome update control. Verify
rejection of older revisions and unrelated targets, backends and bases.
Exercise boot verification, inactive-slot activation, state preservation,
failed-trial rollback and the reviewed recovery path. The initial install starts
with fresh state and checks existing stock firmware read-only. It does not
depend on a live upgrade run.

Like the [Voice PE OTA configuration at `8ba314e`](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L497-L498),
Biscuit does not require microphone mute for OTA. A recovery-based update still
requires a healthy running slot and read-only confirmation that MISC already
selects recovery. The recovery installer and OTA app do not write MISC; only
marked recovery init re-arms it. Check that a normal reboot returns to Encore on
the exact target and that the clock is valid for TLS and feed expiry; do not
bypass either check. The starter runs a supervised BusyBox
NTP client against `time.cloudflare.com` and `time.nist.gov` (outbound UDP 123).
It retries after network loss without holding up enrollment, voice or LAN
startup. A stale clock can still prevent updates until a time server is reachable.
An approved update stages only the inactive cache slot,
sets a durable high-water mark before publishing the selector, and requests a
reboot. Recovery spends the trial attempt before switching to the new root.
The health service commits only after sustained runtime readiness; a failed
update trial reboots to the prior good slot without lowering the high-water
mark. These are update reboots, not permission to reboot during first install.

After initial install and enrollment, separately approve a different-version
upgrade on the same device. Verify that the newly created identity, Wi-Fi,
ESPHome Noise key, Bluetooth bonds and settings survive, and that the new
version reaches normal health and reconnects to the same Home Assistant entry.
A reinstall or reset does not count. Until this run passes, live upgrade
compatibility is unverified. A signed private second version can exercise the
intended public path; actual private-to-public qualification requires real
public release bytes and trust.

### Read provisioning and native trial diagnostics

Biscuit records Improv and native A/B trial milestones by default. First-boot
Improv runs under `enrollment`, not `app`; its live log is
`/run/encore/services/enrollment/output.log`. Look for `dot: improv` events
for the Action authorization window, accepted or rejected Wi-Fi settings,
association, IPv4, and the join result. `supplicant_reconfigured` means the
supplicant accepted the reconfigure request, not that it associated. The new
events do not include Wi-Fi settings, addresses or Bluetooth peer identifiers.

For native trials, look for `encore native-ota:` in `dmesg` or the system boot
log. Distinguish `watchdog_armed`, `firmware_management_stable_requesting_confirmation`,
`slot_confirmed` (boot control accepted), and `watchdog_disarmed`. Voice errors
and entry to management-only mode are recorded separately in the app log. A
confirmation error, marker error, or watchdog deadline has a separate event.
`firmware_management_probe_failed` records a fixed `reason` when the failure
changes or returns after a successful sample. For example, `wifi_not_ready`,
`management_handshake_failed`, and `revision_state_unavailable` distinguish
Wi-Fi readiness, encrypted session setup, and local update state. Unrecognized
output becomes `probe_failed`; raw probe output is not retained.
A missing event is not proof that the step did not run: a failure before base
startup, inaccessible `/data`, or an abrupt reset can prevent the collector
from saving the latest records.
Read `dmesg` over live USB serial if the trial never reaches the collector.

On installed ARM64 systems, bounded boot logs keep `current` and `previous`
under `/data/encore/diagnostics/enrollment/` and
`/data/encore/diagnostics/system/`, with a `boot-id` alongside each retained log.
After fallback, compare those IDs; the failed trial may be under `previous`.
The loggers do not change any health decision or update timeout.

## Build locally

Use Linux, Python 3.12+, Go from `go.mod`, AArch64 cross GCC 14.2.0,
binutils, make, Git, xz, flex, bison, libssl/libelf development headers, bc and dtc.
The initial build was checked using Debian GCC 14.2.0-19 and binutils 2.44.
The build uses the [shared kernel.org Linux 6.1.194 pin and MT8163 patches](../../../platforms/linux/mt8163/README.md)
and the exact [Amazon microphone FPGA source archive](FPGA-PROVENANCE.txt).
It checks the two archive hashes and the extracted FPGA bitstream hash. The
historical input filename `linux-source.tar.gz` is kept in release receipts;
its current contents are the kernel.org xz archive.

```sh
make biscuit-build
make biscuit-base
sh devices/biscuit/packaging/fetch-kernel-inputs.sh build/kernel-inputs
make biscuit-kernel BISCUIT_KERNEL_SOURCE=build/kernel-inputs/linux-source.tar.gz \
  BISCUIT_FPGA_SOURCE=build/kernel-inputs/Echo_Dot_src-6.5.7.1-20251024.tar.bz2
```

The output directory must not already exist. It retains the patched source,
build tree, AArch64 Image, Biscuit DTB, effective configuration, System.map
and a hash manifest marked `NON_RELEASE_NOT_FOR_FLASHING`.
The kernel builder itself does not create an Android boot envelope or rootfs.
The builder checks config requirements after `olddefconfig`, and refuses a
manifest if recorded source inputs changed during compilation. It records
local build input hashes alongside the pinned kernel source revision.

The native kernel requires `CONFIG_NETDEVICES=y` for `SO_BINDTODEVICE`.
The retained Dev21 configuration omitted it: BusyBox 1.37.0 could acquire an
initial DHCP lease through an `AF_PACKET` socket, but exited with
`can't bind to interface wlan0: Protocol not available` when switching to a
UDP socket for renewal. A 12-hour lease reaches this path after six hours.
This is separate from the radio firmware assert and dump-recovery defects.
The build checks that this option survives Kconfig, and `make biscuit-check`
guards its presence in the native fragment. Existing images need rebuilding;
the DHCP supervisor's restart policy is unchanged.

For runtime verification on an explicitly authorized disposable bench boot,
acquire a lease, send one `SIGUSR1` to that boot's `udhcpc` process to request
renewal, and check for a DHCP ACK, the `renew` hook, and a still-running client.
Use the same userspace/server with old and corrected kernels: the old kernel
should produce the bind error and exit before sending a renewal; the corrected
kernel must complete renewal. This avoids waiting six hours. A fragment check
or socket-object compilation alone is not a completed runtime renewal test.

`stp-read.patch` makes `/dev/stpbt` blocking reads wait for queued RX bytes
or a completed chip reset, not a latched notification. An empty wake is not
an I/O error. The starter uses the pinned `-encore-biscuit-arm64-stpfix1`
kernel with the retained `audiofix1` rootfs as its userspace input.

The `-btm1` kernel introduced `btm-reset-fallback.patch`. The MediaTek
driver's full-mode dump parser could exhaust its shared work pool and leave
the radio in dump mode without a reset request. The existing worker now
handles one dump and recovery request at a time without allocating from that
pool. With fewer than two slots free it logs that it skipped optional
diagnostics and requests the existing whole-chip reset if auto-reset is enabled.

On `-btm1`, retained logs showed the worker faulting before reset while
collecting diagnostics. `-btm2` uses `memcpy_fromio()` for both paged dump and
trace reads and validates that each copy fits the mapped region and its
destination. This does not fix what triggers the firmware dump. To verify
recovery after a naturally occurring firmware dump, check the reset result,
post-reset Wi-Fi association and traffic from the AP and a LAN peer, Bluetooth
recovery, and an unchanged Linux boot ID; local carrier alone is not recovery.

`btm-recovery-log.patch` adds the same diagnostic breadcrumbs to either the
old `-btm1` or fixed `-btm2` kernel source without changing reset policy. A
RAM-only userspace logger on an already running build cannot add missing
kernel breadcrumbs. New `-btm2-diag2` builds log `encore radio:` dump start,
dump/trace return values or skip reason, and the WMT reset start and return
value (0 success, 1 failed, 2 already ongoing). This result covers the chip
reset and notification dispatch, not asynchronous WLAN recovery. The system boot collector
retains those messages with the boot ID in `/data/encore/diagnostics/radio/`,
separate from the noisy, bounded system log. After a fresh successful reset it
checks association and tries a single ping to the WLAN IPv4 gateway at most
every five seconds for one minute. Logs record changes and the outcome, not
network identifiers. A gateway reply is local reachability, not proof of a
fresh DHCP lease, Home Assistant connectivity or Bluetooth recovery. No reply
means unconfirmed, since a gateway may ignore ping. As with other boot logs,
an abrupt power loss can drop the last unsynced batch.

Compared with `diag1`, `diag2` records `host_assert_state` before any dump
collection (including when collection is skipped). This is a locked snapshot
of the driver's attribution fields, not proof of the initiating fault:
`enabled=1` includes numeric `driver` and `reason`; `enabled=0` omits those
fields because they can retain an earlier incident's values. `unavailable`
means the attribution structure was absent. No host attribution does not
prove a firmware-initiated assert, and the snapshot has no incident identity.
After the existing firmware parser successfully extracts an assert signature,
`assert_signature` retains at most 64 bytes with non-printable bytes replaced
by `?`. It contains the parsed signature, not a raw dump or network identifiers.
Its absence may mean collection was skipped, faulted, or could not parse the
signature. These breadcrumbs do not change or harden the existing parser.
Preserve boot IDs, kernel timestamps, and matching AP logs to distinguish
precursors from consequences before proposing an assert-prevention change.
Previously assembled `diag1` images do not contain these new breadcrumbs;
they must be rebuilt with the new diagnostic version before testing them.

`diag3` adds the pre-reset WLAN ifindex, whether the WLAN reset-end callback
queued work, whether the worker found WLAN previously powered, and the WLAN
function-on and driver probe outcomes. The radio log and flight timeline retain
these markers. During the existing one-minute post-reset check, they also log
whether `wlan0` is missing and, when present, its ifindex and the supplicant's
allowlisted state. A changed ifindex indicates a recreated interface, not a
successful supplicant rebind. The flight timeline records `wifi_rebind_failed`
when the supplicant explicitly reports a driver initialization failure after
interface add. An existing interface with unavailable or disabled supplicant
state is evidence to investigate, not proof of a failed rebind. The collector
does not restart anything or log SSIDs, addresses, or raw status output in
these markers. To verify on a bench Dot after a radio reset, check the callback,
probe, ifindex and supplicant sequence against AP association and traffic under
the same boot ID. Use a rebuilt kernel and matching recorder; old logs cannot
recover these missing observations.

`-wmtcb1` keeps reset callback registrations outside WMT's transient state.
The built-in WLAN driver registers during kernel init, before the first
`/dev/stpwmt` open clears `gDevWmt`. On `diag3`, a whole-chip reset could
therefore remove `wlan0` and dispatch `RESET_END` successfully without queuing
WLAN restart work. The controlled baseline on dev.31 reproduced this without
a firmware assert. The first Wi-Fi bring-up uses a separate power-on request,
so successful cold-boot association does not cover the reset path.

For a private hardware comparison, keep the installed userspace and radio
firmware unchanged and repeat the same single whole-chip test over USB. Check
that the boot ID stays the same and the trace shows WLAN `RESET_END`, restart,
function-on and a successful probe. Then verify association, DHCP and gateway
reachability, and reconnects from Home Assistant and Voice Incubator. A kernel
probe alone does not show that the supplicant, DHCP or app recovered. This
change does not address the underlying radio firmware assert. The bedroom
Biscuit's bootloader accepted the image download but rejected `fastboot boot`
as an unknown command. For a Dev OTA comparison, record the running revision
and keep the previous confirmed slot intact. The boot trial does not test
post-reset Wi-Fi recovery.

On dev.35 a bench reset restored WPA on a new `wlan0` ifindex without IPv4.
The original bridge stayed in a blocking STP read even after reporting a write
error, so the adapter could not be reopened. In the follow-up on the same
build, a RAM-only nonblocking bridge exited and released STP and VHCI after
one reset. An exclusive Bluetooth reopen, fresh DHCP discovery, and a normal
Encore restart restored all Home Assistant entities and a real voice turn on
the same boot. That test recovered services manually.

On Voice PE at [`8ba314e`](https://github.com/OHF-Voice/firmware-voice-incubator/tree/8ba314e68ff4a23b5c08b78fa21926104bbabba2),
ESPHome owns Wi-Fi, the firmware's Wi-Fi callbacks update the LEDs, and the
Incubator protocol leaves reconnect to the app after the socket closes. On
native Biscuit, a combo-chip reset can replace WLAN and invalidate the STP
transport. The native service coordinator owns Bluetooth, DHCP and Encore.
The bridge reports STP transport loss through a dedicated exit status.
Recovery requires release of the old Bluetooth process group, HCI adapter
and device handles, then WPA association on a replacement WLAN. These are
device and process signals, not matches on the logs or on a specific firmware
assert. An ordinary Wi-Fi roam, a bridge exit for a different reason, or an
unconfirmed OTA trial does not restart the services.

The coordinator stops and reaps the old DHCP and Encore workers before
starting a fresh Bluetooth stack and DHCP client. It waits for the new D-Bus
adapter, a lease configured by the new DHCP client and a global IPv4 address
on the replacement interface. Encore runs the usual BLE validation and
startup checks; the saved Bluetooth proxy preference and privacy checks are
unchanged. There is one recovery attempt per incident, with a 60-second limit
per phase. After a successful recovery, a fresh qualifying incident can start
another attempt only if at least 60 seconds have passed since the previous
attempt started. A repeat inside that window records `cooldown result=blocked`
and parks without queuing a retry. An incomplete attempt is also logged and
parked; neither case restarts the device.

Qualify the automatic path with the same single bench reset. On the same boot,
verify the old DHCP process exits before the new client acquires a lease,
confirm route and gateway reachability, then check Bluetooth readiness, full
HA entity recovery and an Incubator voice turn. Management alone is not a pass.
On a dev.35 Biscuit with the coordinator and nonblocking bridge loaded in RAM,
one bench reset changed the WLAN ifindex from 4 to 5. The coordinator brought
local services back within 12 seconds of detecting transport loss, without a
reboot or manual re-arm. All 13 Home Assistant entities returned, the saved
Bluetooth proxy remained on, and a fresh Incubator voice turn played a reply.

`make biscuit-check` compiles the production recovery worker with host doubles
that return ordinary diagnostic errors. The test verifies that reset is still
requested, attribution is logged before collection, and the bounded signature
cannot inject extra log lines. A second regression compiles the old and fixed
paged dump/trace copy blocks directly from `btm-reset-fallback.patch`. Its
synthetic I/O mapping rejects ordinary copies: the old blocks fail that
contract and the fixed blocks pass byte-content, source-range, destination
limit, trace truncation, and missing-mapping checks. This tests the driver's
I/O API contract, not ARM instruction behavior or the overnight alignment
fault. Neither host test triggers a firmware dump or tests an assert on
hardware. A period without asserts is not evidence of recovery or prevention.
The private starter's retained Image/DTB policy is unchanged.

### Persistent flight recorder

Native builds retain an allowlisted timeline in
`/data/encore/diagnostics/flight/`. This requires the installed runtime's
persistent `/data`, not the recovery probe's RAM-only `/data`. Collect the
whole directory after reconnecting USB: `current` is the retrieval boot,
`previous` is the last nonempty boot, and `history/` holds two older nonempty
boots in numeric generation order (not wall-clock order). Normal service and
system logs remain alongside it with their existing two-boot retention.

Each flight boot contains `boot-id`, `identity`, and up to two 64-KiB timeline
segments (`log.1` then `log`). `identity` records the kernel release and hashes
of the installed build manifest, Wi-Fi firmware and WMT configuration, or
explicitly says an input was unavailable. Every queued record includes UTC,
boot-relative uptime, a producer PID/sequence pair and the kernel clock's
synchronization status. Kernel-derived events also retain the original kmsg
sequence and timestamp: the UTC prefix is collection time, not event time.
Clock synchronization is the kernel's report, not an accuracy guarantee.

The timeline includes association/disconnection and numeric reasons, emitted
WPA key-negotiation/rekey outcomes, DHCP lease durations, renewal requests,
hook entry and lease loss, app connection transitions, service exits, radio
recovery milestones and kernel-fault markers. DHCP hooks report invocation,
not successful interface configuration. The separate `service_recovery`
events record the incident ID within the boot, the phase, outcome and elapsed
seconds. `local_services result=ok` means local readiness, not that Home
Assistant or the voice client completed a request. Once a minute a separate
observer checks association, an IPv4 gateway reply and DHCP process presence,
including before any failure. An unanswered ping is unconfirmed reachability, not proof
of disconnection; a present process is not proof of a valid lease. These probes
do not change association, DHCP ownership or radio-reset policy. Only events
actually emitted by the current supplicant/firmware can be retained.

The first network incident and first radio/kernel incident in each boot freeze
the preceding timeline in `incident-network` and `incident-radio` (up to
128 KiB each). Later noise cannot replace these snapshots; later incidents
remain in the rotating timeline. Four flight boots occupy at most 1.5 MiB of
log payload, plus small identity files. With the six existing sources, steady
log payload is at most 3 MiB. Atomic-write/archive staging temporarily needs
additional space. Directories are 0700 and files 0600. Flight summaries omit
addresses, SSIDs, credentials, audio and packet contents; firmware-provided
assert text is fingerprinted, while the existing radio log retains its bounded
parsed signature. Existing raw service logs are not newly redacted.

The disk writer coalesces critical events for 100 ms instead of waiting for
the ordinary five-second batch timer. This is a flush request, not a hard
deadline: collection, scheduling and storage can delay it. Producers never
wait on persistence. Queues and retry batches are bounded; loss counters,
kernel-ring overruns and persistence failures are recorded when writing is
possible again. Startup records wait in bounded memory for storage readiness.
Snapshots and boot metadata use file sync, atomic rename and directory sync;
an older boot is durably archived before eviction. Interrupted archive staging
is retried without publishing partial copies. Failed writes can leave duplicate
sequence IDs or an incomplete trailing record; use complete newline-terminated
records and boot/uptime identity when reconstructing a timeline.

This survives abrupt process termination and is designed for power loss after
successful filesystem sync, assuming the filesystem/device honors flushes.
It cannot save an event the kernel never emits, a record still in RAM when the
kernel freezes, or recover ordinary RAM-backed pstore after unplugging power.
Host tests cover ungraceful writer death, restart/rotation, interrupted archive
states, storage retry, overflow and redaction. They are not an eMMC power-cut
qualification. On an authorized physical test, generate a harmless marked
incident, cut power without orderly shutdown, then retrieve it over USB and
verify the pre-failure context, boot identity and retention across later boots.

## Contracts implemented

- Microphone capture requires this kernel's standalone privacy node to report
  unmuted. The native runtime requires the exact input names `mtk-pmic-keys`,
  `keys`, `action_key`. The latter two are platform node names used by
  `gpio_keys`, not `gpio-keys` compatible strings. All three groups are required.
  There is no silent legacy fallback.
- Speaker configuration selects `Speaker Codec Profile=Flat` before playback
  prepare. Existing conservative software gain/routing remains; no copied
  positive gain boost, Radar crossover or claimed acoustic calibration.
- Ring writes use `scaled_frame`, appending scale 3 (Imax/4) for every channel
  on **every** frame. The newer driver's legacy `frame` resets current to full;
  simply skipping the missing `led_current` write would be wrong. Ring
  animation, priorities, software PWM limits and channel orientation are unchanged.
- `capture.patch` is GPL-2.0-only, applies with zero fuzz to the pinned capture
  driver, and restores integer, volatile, read-and-clear `FPGA Overruns` and
  `Kernel Overruns` controls. Increments/get-and-clear share the same spinlock;
  counters saturate at LONG_MAX and survive stream restart until observed.
  SPI/invalid-frame loss is reported too. Producer/copy serialization and
  absolute produced/consumed accounting detect full-ring overwrite, rather than
  comparing modulo pointers. A failed user copy does not consume samples.
- Capture STOP sets running false; the worker never sets it back to true.
  ALSA `sync_stop`/`prepare` flushes outstanding work; prepare clears the buffer
  and positions before restart. Existing Encore privacy/loss gates are retained,
  not bypassed to make startup pass.
- The DT adds a distinct experimental Biscuit model and restores the three
  vendor Biscuit virtual-thermistor parameter tuples, with their provenance.
  Upstream raw-temperature thermal zones/efuse handling remain. Vendor weighted
  contributions are not exposed as calibrated enclosure temperature, and no
  unverified trips or GPIO polarity changes are invented.
- `usb-rescue` configures one configfs ACM gadget without Android USB nodes,
  partition writes, a rootfs dependency or mic-power GPIO changes. It refuses
  an unknown/partial gadget or an ambiguous controller, and waits boundedly
  for UDC/tty registration. It is included in both initramfs and RAM-root service
  composition, **not proof of USB enumeration or working hardware rescue**.

## Verification and remaining acceptance

The Biscuit boot image targets the MT8163 board and its bootloader, not QEMU's
generic ARM `virt` machine. A substituted VM can check userspace orchestration,
but does not establish that the actual Biscuit image boots or its drivers work.
No QEMU build target or emulation configuration is part of this device package.

```sh
go test -race ./...
make biscuit-check
```

The source pin is kernel.org stable 6.1.194 plus checked-in device/vendor
patches originally brought over from LibreEcho, not stock mainline. Keep `ARCH_MTK_PROJECT="radar"` as upstream
provenance, not an assertion that the boards are identical. The existing
release validator must continue rejecting this single-DTB payload.

Before any authorized hardware trial: supply/verify the saved unit recovery
header and independent recovery plan; audit amp/DAC mux polarity and safe speaker limits;
verify privacy timing/electrical behavior, channel order, loss/drain/underrun;
qualify raw thermal readings/trips/cooling, sensor/aux-LED population, actual
input events and ring mapping; qualify WMT startup, firmware paths, factory
DT-IDME identity and BLE bridge on 6.1; then test simultaneous voice, Sendspin,
BLE and Wi-Fi plus reset, rescue and power-loss/rollback behavior. Existing
base firmware links include `/lib/firmware`, but that is not radio acceptance.
The RAM-root trial's ephemeral state is intentional, not production update or
power-loss qualification. Establish USB peripheral role/enumeration on Biscuit;
this code does not force GPIO35 or claim Radar's USB wiring is equivalent.

The kernel embeds `i2s_to_spi_v34.bin` from the original Amazon archive; see
the [exact bitstream's provenance and redistribution exception](FPGA-PROVENANCE.txt).
The current recipe does not retain the recovered `amzn-fpga-oracle-tail.h` or
package stock Wi-Fi/Bluetooth firmware.

Board-specific kernel, DT, boot, routing, privacy-path and ring-current contracts
remain in `devices/biscuit`. Runtime ALSA, input, mixer and privacy-gate mechanics
use `platforms/linux`. Radar is a separate future board; common SoC ancestry
does not establish equivalent wiring or justify a speculative shared board API.
Historical retained userspace provenance is preserved, not renamed or relabelled.

## ARM64-first hardware trial

The historical Linux 6.1 ARMv7 trial is retained in Git history only. The
remaining RAM-root builder is AArch64, for offline assembly and supervised
bring-up; its output is not an installer input.

`arm64_probe.py` builds one full-feature kernel: CONSYS/Wi-Fi, stpbt/vhci,
ALSA/ASoC, microphone FPGA, privacy, buttons, ring and sensors.
`arm64_assemble.py` builds native AArch64 helpers and an Alpine 3.22 RAM root.
Without `--private-runtime`, this composition starts only USB rescue; it does
not run the historical one-shot peripheral sweep. That sweep and follow-up
bench helpers are not part of the maintained source or runtime.

Secondary CPUs remain disabled: the ARM32-only `mt-boot` PSCI/MTCMOS sequence
needs an ARM64 port. CPU frequency scaling/idle are also deferred. Four Kconfig
gates expose the existing clock, pinctrl, CONSYS and MT8163 SCPSYS implementations
to ARM64. The MT8163-specific power-domain provider is required; the generic
SCPSYS option alone does not bind this board's DT. The first physical ARM64
trial booted with working USB but lacked that provider: codec MCLK attachment
failed and the unprobed CONSYS platform device caused a runtime-PM NULL
dereference. Require `CONFIG_MTK_SCPSYS_MT8163=y`; WMT power entry points also
reject an absent platform device rather than dereferencing it.
The connectivity patch was made in its owning repository's `linux-6.1-in-tree`
branch at `c96a44de2474d9f9c086a40156c132ab81772e82` and exported here; it removes
an unused ARM32-only `asm/memblock.h` include and guards missing platform devices.
Do not edit that subtree in place.

The second physical trial (`6.1.178-encore-biscuit-arm64-hw2`) booted AArch64
with working USB and completed all 19 stages: 18 passed, playback timed out.
It registered 192 ALSA controls, captured 15,809 microphone frames (9 channels,
16 kHz, S24_3LE; samples discarded), scanned Wi-Fi and powered Bluetooth hci0.
Kernel taint remained zero. The playback diagnostic reached SETUP with zero
delay before its deadline: nonblocking DRAIN still returned EAGAIN after
completion. The shared ALSA implementation now checks native STATUS for SETUP
before accepting completion. One corrected RAM-only helper on the same hw2
boot submitted/drained 24,000 frames and passed in 2,406 ms within the unchanged
four-second budget. Amplifier Off, kernel taint zero and unchanged radio/USB
owners were verified afterwards, and the temporary helper was removed. This
is not acoustic, signal-quality, physical button/ring, Wi-Fi association or
sustained simultaneous-load qualification; the installed trial helper still
predates that drain correction, so the original full run remains 18/19.

Use the same pinned source archive as above and AArch64 GCC 14.2.0. The assembler
requires the retained Alpine v3.22 AArch64 `busybox-static-1.37.0-r20.apk` from
`https://dl-cdn.alpinelinux.org/alpine/v3.22/main/aarch64/` and checks its exact
APK/executable hashes. Preserve its GPL-2.0-only source/notice obligations before
distribution. Retain the native base's `lib/apk/db/installed`, authenticated APKs
and hashes; never relabel ARM32 package evidence as AArch64. The trial includes
ALSA utilities, BlueZ 5.82 and wpa_supplicant, not PulseAudio or PipeWire.
`sh devices/biscuit/packaging/base.sh OUTPUT.tar.gz` builds the AArch64 package
base. The authenticated standalone apk tool can build the same package set
where a Docker daemon is unavailable.

The SPI microphone driver requests `i2s_to_spi_v34.bin` during kernel device
probe, before the store mounts. Pass the pinned source archive's retained
`firmware/i2s_to_spi_v34.bin` to the assembler: it checks SHA-256
`77a558bacdaaf9e343f02f2d74f27a5f2bb2dc8b6d66cc2499b60ed14ef62fe6` and includes
it in both initramfs and RAM root `/lib/firmware`. Its redistribution/source
grant remains unresolved; this is a private hardware trial, not a release.

The source-built trial zero-fills the 1,804 bytes after that bitstream, keeping
the 32,768-byte SPI transfer. It does not use or retain the recovered Linux
3.18 tail in the patched source tree. For a corresponding source kit, package
that patched tree, not the original upstream archive containing the tail.
This does not change the sealed kernel currently pinned by the starter builder;
review and qualify the new kernel and pin its matching inputs separately.

```sh
python3 devices/biscuit/packaging/arm64_probe.py \
  --source-archive /path/to/retained/linux-source.tar.gz \
  --fpga-source /path/to/retained/Echo_Dot_src-6.5.7.1-20251024.tar.bz2 \
  --output .amp/in/orb-backup/biscuit-arm64-kernel
```

The installed Kaeru `ab93750` payload contains the executing older LK, not the
generic `lk_a/b` image. Its embedded LK SHA-256 is
`2fafb90c5d3a7a844fb784ddc92851dc5ef18dbe868b7635814de08a16b7b30f`.
The decoded ARM64 path inflates gzip (28 MiB bound), takes the destination from
the Android header and locates an appended DTB with root `version` `evt`.
The assembler preserves the audited unit header except sizes/ID, sanitized
command line and deliberate kernel address `0x40000000`/selector
`bootopt=64S3,32N2,64N2`. It checks Image alignment, ATF/ramoops/staging/ramdisk/DT
windows and the 16 MiB recovery-partition bound. It invokes no device tools.
These layout checks are not proof the physical ARM64 handoff succeeds.

Supply `--kernel-directory`, `--base-rootfs`, `--base-sha256`, `--busybox-apk`,
`--microphone-firmware`, `--template` and `--output` to `arm64_assemble.py`. Stage the separate checksummed
rootfs at `/store/encore/arm64-probe/rootfs.tar.gz`, leaving ARM32's rootfs intact;
init mounts the store read-only without journal replay. The demonstrated test
route replaces recovery, then explicitly reboots to recovery. Cold Volume Down
→ fastboot → saved TWRP returns independently of Linux USB. No bootloader or
supporting partition change is required.

### Integrated private ARM64 runtime

`arm64_assemble.py --private-runtime DIRECTORY` consumes the sealed native
pre-rename runtime manifest/binary/overlay inputs, checking every recorded
source and binary hash before composition. It keeps the same hw2 Image and
DTB, but targets the separate `/store/encore/arm64-runtime/rootfs.tar.gz`.
It does not stage that file or flash/reboot anything. Preserve the previous
rootfs/recovery files when preparing this trial.
The runtime retains `speaker-office`, prior manufacturer/model metadata and
the prior BlueZ implementation without an adapter Alias write. Music and
Bluetooth proxy remain off; no ARM32 Sendspin helper is introduced.

BusyBox init owns USB independently, plus separate guarded base, WMT, WPA,
foreground DHCP, Bluetooth, network-manager and app services. Each gets one
attempt per boot; a failed service parks rather than respawning peripheral
access repeatedly. The base verifies firewall/USB before enabling radio
dependencies. WPA uses its normal RAM config path, DHCP owns `/run/udhcpc.pid`,
and the unchanged app entry path waits for DHCP and Bluetooth before normal
`PrepareNetwork`/`Run`. No saved Wi-Fi means physical-Action-authorized Improv,
even if some external mechanism has already associated wlan0. Provisioning
readiness is the fresh PID/heartbeat in `/run/encore/provisioning-ready` after
GATT registration/advertisement/BlueZ health. Once Wi-Fi is configured,
`/run/encore/ready` reports readiness for ESPHome onboarding or, with a valid
key, normal audio startup. It cannot substitute for Wi-Fi provisioning readiness.
Config/keys/bonds/credentials stay in RAM. Rootfs regular files must fit 96 MiB
of its 128 MiB tmpfs.

Runtime USB shells use the retained BusyBox `setsid -c` to acquire a controlling
TTY, with explicit script input rather than an interactive line editor that
can request cursor-position responses from a framed serial client. RAM-root
and initramfs rescue both expose a single ACM console. USB rescue does not
depend on WMT, WPA, BlueZ, the app, or a working store, but still requires a
functioning kernel and USB controller.

### Private ARM64 playback SRAM repair

`playback-sram.patch` is applied after the capture/ARM64/connectivity patches
by the default Biscuit kernel builder.
The hw2 playback driver exposed Device-memory SRAM as `runtime->dma_area`,
letting generic ALSA silence use ordinary RAM memset during RUNNING SW_PARAMS.
The repair leaves that RAM pointer null and installs byte-based I/O-safe
`fill_silence` and `copy_kernel` operations through `pcm_construct`, preserving
ASoC's remaining operations. Linux 6.1 has no component-level hooks for those
two operations. Existing prepare/user-copy retain `memset_io`/`memcpy_toio`;
the advertised signed formats use zero silence, and MMAP is not advertised.

The patch adds a source-extracted SW_PARAMS/silence regression to LibreEcho's
contract runner. It covers signed formats, byte/frame conversion, ring wrap,
bounds, locked execution and kernel-copy; the unchanged driver is a negative
control. These host contracts and an AArch64 kernel build are not physical
SRAM qualification. The private `audiofix1` composition uses a distinct kernel
localversion and rootfs path, and boots USB plus base only: no automatic
radio/network/app/PCM startup. Its separately sealed handoff carries exact
inputs, build/assembly recipes, hashes and a manual fault-path diagnostic.
Keep the previous sealed images and recovery assets. A fresh healthy boot and
independent USB/health audit must precede any bounded PCM regression; no
Bluetooth fix or acoustic/capture/provisioning qualification is implied.

One separately approved physical `audiofix1` regression has now passed with
the corrected `pcm-silence-check2`: PREPARED through zero prefill, explicit
START, RUNNING/empty queue, boundary-sized RUNNING SW_PARAMS silence, continued
RUNNING and DROP. Exact kernel/taint0 and independent USB remained healthy,
with no new fault signatures, D-state or PCM owner. This qualifies that narrow
fault path only, not audible playback/Drain, capture, privacy, gain, thermal,
coexistence, general runtime or BLE enrollment. The normal codec lifecycle
unmutes/mutes; zero samples do not prove amplifier-off or acoustic safety.

The sealed `audiofix1` userspace also exposed an early bootstrap dependency:
`runtime-service` needed mkdir before base installed BusyBox applet symlinks.
Its source now invokes BusyBox explicitly for mkdir and sleep, including
failure/parking paths; the regression begins with an empty applet PATH. The
physical boot used a RAM-only applet installation workaround. Existing sealed
images are not changed by this source correction; a later separately prepared
package must include it for autonomous startup on the next boot.

### Persistent candidate activation hold

The shared `packaging/slotctl` and `health` now recognize an explicit `held`
candidate state for supervised bring-up. Repeated boots select that slot
without spending trial attempts, and health neither commits it nor runs its
failure/reboot budget, even if a readiness marker exists. Explicit `slotctl arm`
requires the booted slot to equal the active held slot. It transitions to
`trial 1`: the running boot is the first attempt, with one subsequent attempt
remaining. Repeating arm cannot replenish that budget. Stable runtime health
can then commit normally; a held slot cannot be committed directly. Existing
install/update defaults remain ordinary trial states, not held.

The volatile ARM64 trial output remains incompatible with the installer. Use
only the distinct persistent starter format described above for a transition.
