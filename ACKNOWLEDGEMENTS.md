# Acknowledgements and included material

Thanks to the **Techo5**, **Kiosk Satellite**, **LibreEcho**, and **Voice
Incubator** contributors for sharing their work. We used it to understand Echo
hardware and bring Home Assistant voice to Encore. Encore is an independent
project. For license and source files, see the [notice index](licenses/README.md).

## Projects we consulted

- [Techo5](https://github.com/farooqu/techo5), inspected at
  `2b091439765d5f881de4b89255b8cf0637d80cba`.
- [Techo5 Panel](https://github.com/farooqu/techo5-panel), inspected at
  `14c16fea2fbc64ce9b706009a3fed16766523e6d`.
- [Techo5 Dot](https://github.com/farooqu/techo5-dot), inspected at
  `b2a50c74bbe8b34785748574aa39fbd045fc4e46`.
- [Kiosk Satellite](https://github.com/jxlarrea/lineageos-echo-kiosk-satellite),
  including its Biscuit HAL as a hardware reference.
- [LibreEcho](https://github.com/aslater3/LibreEcho-Platform), including its
  MediaTek board profiles and the kernel source identified below.
- [Voice Incubator](https://github.com/OHF-Voice/voice-incubator) and the
  [Voice Preview Edition](https://www.home-assistant.io/voice-pe/) as references
  for voice behavior and protocol integration.

Techo5's NOTICE credits Yuri Gelfand's MIT **EchoLocal** for its daemon code.
It traces its microWakeWord frontend to Julian Imhof's MIT **echo-dot-assist**,
**TensorFlow Lite Micro**, and **KISS FFT**. It also credits Serge Zaitsev's
**microwakeword**, along with model sources and other dependencies. See the
notice for the full credits and applicable terms.

We also consulted **Home Assistant Assist**, **ESPHome**, and **Linux Voice
Assistant**. Encore doesn't include Kiosk Satellite app code or assets. None
of these projects endorses Encore by appearing here.

## Code Encore includes

- `core/wake/mwwfront` and `core/wake/mixednet` reuse Techo5's pure-Go
  microWakeWord frontend and Voice Incubator mixednet executor at the Techo5 pin
  above, with Encore imports. The frontend's Julian Imhof MIT, TensorFlow Authors
  Apache-2.0 and Mark Borgerding BSD-3-Clause notices are in
  `licenses/Techo5-NOTICE.txt`; the executor's provenance and Apache-2.0 license
  are in its package and `licenses/Mixednet-NOTICE.txt` / `licenses/Apache-2.0.txt`.
  The model and reference fixtures are for tests. Encore ships no trained wake
  model. Models you supply keep their own terms. `backends/incubator/models.go`
  follows Techo5's MIT model transfer checks and lifecycle.
- The Android build downloads pinned source and compiles only the `player` and `shared` library modules of
  [SendspinDroid](https://github.com/chrisuthe/SendspinDroid) at
  `bd1d90a8f79b8b78c1ee924a0e6c14016ed1f1e2`, verified by archive SHA-256.
  `licenses/SendspinDroid-MIT.txt` preserves its MIT license. No upstream Android
  app UI is included. Its pinned Gradle dependencies retain their respective
  upstream licenses; a release still needs a complete transitive inventory.
- `backends/incubator/protocol.go` adapts the small protocol framing implementation
  from Techo5's `echod/internal/feature/incubator/protocol.go` at the commit above.
  See `licenses/Techo5-MIT.txt` for its MIT notice. We keep the upstream
  `licenses/Techo5-NOTICE.txt` for attribution; it also lists code Encore doesn't ship.
- `cmd/btbridge` and its tests, `platforms/linuxble/bluez` Bluetooth client
  and peripheral code, and `core/improv/protocol.go` reuse MIT Techo5 code.
  Encore also adapts Techo5's HCI framing and proxy UUID and flag conversions.
  See `licenses/Techo5-MIT.txt`.
- `github.com/godbus/dbus/v5` supplies D-Bus transport under its BSD-2-Clause
  license in the pinned module source. BlueZ and Linux are separate system
  components with their own licenses; no BlueZ C code or kernel binaries are
  included in the Go runtime. Any device image must carry its own complete
  kernel/module/firmware/system-package source and license compliance inventory.
- `github.com/ygelfand/go-esphome-device` is a pinned MIT Go dependency for the
  native API, Noise transport and mDNS. It and transitive modules remain under
  their own licenses supplied with their source; `go.mod`/`go.sum` identify the
  exact versions.
- `platforms/linux/{alsa,input}` adapts the pinned Techo5 daemon's Linux ALSA/evdev
  primitives, originally from Yuri Gelfand's MIT EchoLocal. Its license and source
  inventory are retained in `platforms/linux/LICENSE.techo5` and `NOTICE`. Dot-local
  routing/control mappings cite that same source rather than claiming new measurements.
- Biscuit's ARM64 echo canceller uses Techo5's NEON dot product and scaled-add
  routines from `echod/internal/lib/vec` at the Techo5 pin above. The MIT license
  for those routines is retained in `licenses/Techo5-MIT.txt`.
- `devices/biscuit/cmd/wmtup` copies Techo5 Dot's two-file MediaTek bring-up
  helper at the pin above. That work credits Wil Bowes's MIT EchoMuse/emOS findings.
  `devices/biscuit/packaging/Techo5-Dot-{MIT,NOTICE}.txt` retain its license and
  complete historical provenance; the latter lists upstream components **not** all
  included here. Encore's small image/slot tooling is informed by that boot-chain work.
- The current Echo Dot build uses [Linux 6.1.194 and Encore's MT8163 patches](platforms/linux/mt8163/README.md).
  The patches credit [LibreEcho-Linux](https://github.com/aslater3/LibreEcho-Linux)
  at `5bc811d3cd7091e8d70f9faa0bc12c5cf4e77ae0`. Keep the matching source kit with
  each distributed binary and preserve the kernel and toolchain licenses.
- The Biscuit image uses Alpine AArch64 userspace; system packages retain their
  own licenses and corresponding-source obligations. The installer obtains
  compatible stock firmware from the device rather than bundling those radio
  binaries. The documented good-faith exception for the exact
  `i2s_to_spi_v34.bin` blob is not legal clearance, publication approval, or an
  exception for a separately recovered FPGA tail. See
  [firmware provenance](devices/biscuit/packaging/FPGA-PROVENANCE.txt) and the
  [current package guide](devices/biscuit/packaging/README.md).
- The [ARM64 Dot Sendspin player](platforms/linuxsendspin/README.md) builds the
  official Apache-2.0
  `sendspin-cpp` SDK at `a4a9b65fb356657e3a39a2ab70b4aae957bf53e0` with
  ArduinoJson (MIT), IXWebSocket (BSD-3-Clause), micro-flac/micro-ogg-demuxer
  (Apache-2.0) and noise-c (MIT plus bundled crypto notices). Exact commits and
  compiler download checksums are in `platforms/linuxsendspin/dependencies.lock.json`.
  The static build uses Zig 0.14.1. Zig and musl retain their MIT terms; LLVM
  runtimes retain Apache-2.0 with the LLVM exception and per-file notices. Keep
  each binary with its notices, build record, and matching source kit.

## Test dependencies

- Home Assistant and its Python dependencies are downloaded separately for the
  development lab under their respective upstream licenses. The lab fixtures are
  Encore test instrumentation, not replacement implementations of HA protocols.
- The real Incubator lab downloads **Voice Incubator** and its HA integration
  separately at documented source pins. Their licenses do not relicense their
  dependencies or models.
  In particular the tested `piper-tts 1.8.0` is GPL-3.0-or-later. Models, voices,
  soundfonts and system libraries have separate terms; see
  [Incubator lab notices](lab/incubator/NOTICES.md). These are local validation
  environments, not dependencies bundled into Encore's Go runtime or approved
  release packages.

Encore's Go runtime ships no Panel Java code, trained wake model, TFLite
interpreter, firmware blob, or sound or visual assets. The separate Dot image
has its own firmware and license terms. Test-only models and audio fixtures
have separate provenance and stay out of device packages.

Encore uses the [MIT License](LICENSE) for its own code and documentation.
Third-party material keeps its own terms. Before distributing binaries,
check dependencies, models, assets, and matching source. Preserve the licenses
and notices that apply.
