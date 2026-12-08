# Biscuit illuminance: driver trial only

Umer's decision on 17 November 2026: **“Keep lux deferred until the driver
interface is safe.”** Biscuit (Echo Dot 2) still does not advertise illuminance
to ESPHome. The Linux 6.1.194 driver now has a measurement endpoint for a trial
on one Dot; this is not hardware qualification or production enablement.

`illuminance_linux.go` is a fixture-tested legacy reader, not an adapter for this
trial. Do not wire it to the runtime or use it as a fallback.

## One-Dot trial on Linux 6.1.194

The [Biscuit recipe patch](packaging/mt8163/0006-biscuit-harden-tsl2540-measurements.patch)
ports the measurement ABI to the imported 6.1 driver. It retains the board's
existing I²C node and fixed-gain defaults. A read of `als_measurement` returns
`1 sequence start_ns end_ns lux ch0 ch1` or a read error, never a cached record
on acquisition failure. The timestamps are kernel monotonic nanoseconds that
bracket the bus read and conversion to estimated lux, not the optical exposure.
The first observation after a configuration change starts a minimum settling
delay and returns `EAGAIN`. This delay and an increasing sequence do not prove
ADC progress, channel latching, sample age, or autozero completion. The vendor
resume path still leaves a suspended device unavailable until reinitialization.

1. Use an exact signed native A/B build containing the patched kernel and retain
   the previous confirmed boot and recovery. Do not flash the raw kernel build
   output. Record the package/boot identity and `uname -r` after reboot.
2. From the device console, find the driver's bound `*-0039` device rather than
   assuming bus number 0. Confirm the probe's TSL2540 ID in the kernel log; a DT
   node without a bound driver is not a pass. Read the new endpoint only:

   ```sh
   for node in /sys/bus/i2c/drivers/tsl2540/*-0039; do
       [ -e "$node/als_measurement" ] || continue
       printf '%s\n' "$node"
       cat "$node/als_measurement"
   done
   ```

   If the first read reports `EAGAIN`, retry after a few seconds. Collect
   timestamped readings in steady light, covered, then uncovered, repeating
   the transitions during ring, voice and Sendspin activity. Never write gain,
   power, or debug registers, scan the shared bus, or inject faults during this
   live pass. Stop if normal operation regresses or the device becomes unstable.
3. Before ESPHome enablement, establish a defensible optical freshness bound
   and qualify read-fault recovery, power/autozero settling and supported suspend
   transitions using a controlled setup. The live cover/uncover trial alone does
   not establish those guarantees. Absolute accuracy additionally requires a
   calibrated reference meter. Android illuminance is separate from this trial.

## Legacy audit: source and units

On 17 November 2026, downloaded Amazon's
[Echo_Dot_src-6.5.7.1-20251024.tar.bz2](https://fireos-audio-src.s3.amazonaws.com/dMUQiRDxI3hFuRDaF0WTumrp71/Echo_Dot_src-6.5.7.1-20251024.tar.bz2)
and checked SHA256
`2f6b7eed8c09cecf7633f01909c6a4085bef691c29ed0d106c75e7b48c7b4721`,
matching `packaging/kernel-inputs.json` and its pinned upstream recipe. Extract
`platform.tar`, then prefix the paths below with
`kernel/mediatek/mt8163/3.18_hl/`:

- `drivers/misc/ams_tsl2540.c`, SHA256
  `7fb81e524e4a1b30862c93bd1eb216ace515e5a834262d662fad969683e301a0`.
  Lines 50–55 and 684–710: probe accepts ID masked with `0xfc` = `e4`, AUXID
  `01`, revision masked with `0xe7` = `61`. Binding is stronger than an I2C
  name/DT node. ID reads themselves do not propagate bus errors, although an
  accepted tuple and subsequent successful initialization are required to bind.
- `drivers/misc/ams_tsl2540_als.c`, SHA256
  `250d8c237cf9d32813c82df30256d762278206b7d2a372561370422176511ca6`.
  Lines 76–91 read two little-endian optical channels. Lines 104–128 calculate
  CPL using integration time, gain, gain extension and `d_factor` (integer
  arithmetic). Lines 272–341 optionally subtract configured dark baselines,
  compute two weighted channel combinations divided by CPL, choose the maximum
  and clamp to 0–65535. Default coefficients describe **NO GLASS**. Lines
  433–448 expose the resulting integer through `als_lux` with no additional
  sysfs scale. Preserve that driver-estimated lux value; do not divide by 1000
  or advertise raw channels as lux. This is not independently calibrated lux.
- `include/linux/i2c/ams_tsl2540.h`: integration-cycle constant 2816, maximum
  lux `0xffff`. Runtime parameters, baseline build option and housing affect
  conversion; source intent does not establish absolute accuracy on a unit.

The recipe provenance connects this source to Encore's current kernel inputs;
it does **not** prove binary/source identity for the already running Techo5 image.
The retained exact-unit probe tuple and cover/uncover response are compatible
with this source, not proof that every driver bit is identical.

## Why production wiring is withheld

`tsl2540_device_als_lux` ignores the return from `tsl2540_read_als`. A bus error
can therefore return a successful-looking value calculated from old channels.
There is no conversion timestamp/counter in this ABI. Repeated equal readings
cannot distinguish steady illumination from stale data. Sysfs mtime cannot fix
this. `tsl2540_get_lux` also divides by CPL without a zero guard, and can change
gain/write registers internally when autogain is enabled.

The adapter checks the audited software-only `als_power_state` and `als_cpl`
show callbacks before `als_lux`, never writes sysfs, and never opens I2C or
calibration/debug attributes. Those separate checks reduce risk but cannot
atomically guarantee safe driver state. Its observation timestamp means only a
completed sysfs read, **not proven fresh optical acquisition**. Application-level
read/permission/parse/timeout failures clear state, but hidden kernel failures
cannot honestly be detected by this reader. It must not be enabled as a live
freshness-qualified entity with this legacy ABI.

The legacy reader fixtures exercise discovery, driver units, darkness,
malformed/out-of-range values and reported read failures only. They do not
qualify either kernel, and earlier Techo5 observations are not evidence of a
successful probe in the exact Encore trial image.
