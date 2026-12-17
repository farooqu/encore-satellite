# Biscuit illuminance trial

The Biscuit ESPHome endpoint exposes **Illuminance** (`lx`) when a bound light
sensor provides `als_measurement`. Encore prefers the TSL2540 at `0x39` and uses
the TSL2584TSV at `0x29` when the TSL2540 endpoint is absent. The runtime polls
every five seconds. An unreadable, malformed, or expired acquisition reports
unavailable; zero lux is a valid reading. Kernels without the endpoint omit the
entity.

Encore applies the unit's factory reference when it has usable 0 and 400 lx
records. It retains the uncalibrated estimate when the records are missing or
invalid. The runtime never writes sensor settings or reads legacy lux attributes.
Neither estimate has been verified against a reference meter.

## TSL2584TSV trial

The [TSL2584TSV kernel patch](packaging/mt8163/0007-biscuit-measure-tsl2584tsv.patch)
exposes the same versioned record on the I²C device after chip identification.
On 656B, Dev.98 published the entity but no fresh readings: `ADC_VALID` stayed
set with the ADC disabled (`CONTROL=0x11`). Instead of waiting for it to clear,
the driver uses the one-cycle interrupt described in the [ams OSRAM datasheet](https://look.ams-osram.com/m/a4a45ba84454eaa/original/TSL2584TSV-DS000352.pdf).
It clears the interrupt with the ADC off, verifies the latch is clear, and waits
for the next conversion to set it and stop integration. It reads both channels
with auto-increment and restores the original ADC configuration on exit.
The read serializes with autozero and suspend, and rejects missing conversions,
bus errors, short reads, and saturation. It never publishes cached lux. The
record timestamps bracket the restarted conversion and channel read. Conversion
uses the applied timing and gain with the vendor's no-glass estimate. The pilot
retains the vendor's fixed gain and timing; its useful room-light range and
accuracy through the Dot's enclosure are not yet known.

Dev.100 captured channel 0 counts of 0–1 with the ceiling light off and 16 at
full brightness on 656B. Both displayed 0 lx because the original record used
whole lux. Version 2 retained millilux. Version 3 emits
`3 sequence start_ns end_ns gain_cycles ch0 ch1` with the product of gain and
integration cycles. This lets Encore subtract both dark offsets before using
the vendor two-channel conversion. Encore scales the resulting millilux by
400 divided by the unit's factory reference (352 millilux on 656B). Versions
1 and 2 still read as before on older TSL2584TSV kernels.

Encore no longer forces version 3 channel sums of six or less to zero. A
Dev.104 light test on 656B measured 0–1 counts with the ceiling off, 4 counts
twice at 22% brightness, and 19/2 at full brightness. The old cutoff hid the
repeatable dim response. The factory formula now gives about 6.25 lx for 4/0
and 1.56 lx for 1/0 on this unit; a single count in darkness may be noise.

After the signed A/B update on the pilot Dot, check that Dev SSH `diagnose`
lists `0x29` bound to `tsl258x` with `als_measurement=true`. The report takes
one bounded sample per bound sensor when the paired Dev SSH window opens. It
shows the sequence, monotonic acquisition timestamps, estimated lux, and both raw
channel counts. Failed reads show `light sample unavailable`. The `diagnose`
command returns that fixed report; reopen the window at each room-light level
to capture a new sample. Compare raw counts even if Home Assistant remains at
zero. A binding alone does not qualify the lux path.

For either supported sensor, the paired report checks the bootloader's `idme/alscal`
device-tree property. It prints only numeric fields from the 0 and 400 lx
factory records, or reports why no record is available. The stored reference
is printed as stored; the fresh sample shows the same lux calculation used for
Home Assistant. The report does not expose other IDME properties.

## TSL2540 trial on Linux 6.1.194

The [Biscuit recipe patch](packaging/mt8163/0006-biscuit-harden-tsl2540-measurements.patch)
ports the measurement ABI to the imported 6.1 driver. It retains the board's
existing I²C node and fixed-gain defaults. A read of `als_measurement` returns
`1 sequence start_ns end_ns lux ch0 ch1` or a read error, never a cached record
on acquisition failure. The timestamps are kernel monotonic nanoseconds that
bracket the bus read and conversion to estimated lux, not the optical exposure.
The driver already handles the dark offsets. Encore scales its whole-lux
estimate by 400 divided by the factory reference (298 whole lux on Office 63FB).
Neither chip's factory scaling clips readings to 400 lx.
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

   In Home Assistant, check that Illuminance moves when you cover and uncover
   the sensor. If the entity is unavailable, use the console read above; if it
   reports `EAGAIN`, retry after a few seconds. Repeat the transitions during
   ring, voice and Sendspin activity. Never write gain,
   power, or debug registers, scan the shared bus, or inject faults during this
   live pass. Stop if normal operation regresses or the device becomes unstable.
3. Before relying on readings for automations, qualify optical freshness,
   read-fault recovery, power/autozero settling and supported suspend transitions.
   The live cover/uncover trial alone does not establish those guarantees.
   Absolute accuracy requires a calibrated reference meter.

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

## Why the runtime never reads legacy `als_lux`

`tsl2540_device_als_lux` ignores the return from `tsl2540_read_als`. A bus error
can therefore return a successful-looking value calculated from old channels.
There is no conversion timestamp/counter in this ABI. Repeated equal readings
cannot distinguish steady illumination from stale data. Sysfs mtime cannot fix
this. `tsl2540_get_lux` also divides by CPL without a zero guard, and can change
gain/write registers internally when autogain is enabled.

Checking `als_power_state` and `als_cpl` before reading `als_lux` cannot
atomically guarantee safe driver state or detect a bus failure that the
legacy driver hides. Biscuit requires the new endpoint even when a legacy
driver reports a plausible lux value.

Earlier Techo5 observations are not evidence of a successful probe in the
exact Encore trial image.
