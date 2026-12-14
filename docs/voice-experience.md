# How Encore works with Voice Incubator

Say your wake word to start a request. Encore listens for the word on your
device. Voice Incubator checks the wake and chooses which device should answer.
Voice Incubator handles the conversation. Encore plays the reply, and Home
Assistant runs the action you ask for. Manage commands in Voice Incubator and
automations in Home Assistant.

Keep Encore and Voice Incubator on a trusted local network. They don't encrypt
voice traffic or verify who connects. Don't forward the voice port. Home
Assistant uses a separate encrypted ESPHome connection for device controls.

## Controls and features by device

| Feature | [Android display](../devices/android-generic/README.md) | [Echo Dot (2nd gen)](../devices/biscuit/INSTALL.md) |
| --- | --- | --- |
| Voice | Use a wake word and read the conversation on screen. | Use a wake word. The light ring shows voice activity. |
| Mic privacy | Mute the mic in Encore. | Use the physical mute button. |
| Listening tools | Incubator can request monitoring, training, or intercom while Encore is visible and can show the recording indicator. | Incubator can request monitoring, training, or intercom while Encore can show the recording indicator on the ring. |
| Sendspin player | Optional. Set up [Music Assistant](sendspin-targets.md). | Optional on current ARM64 releases. Use the same [Music Assistant setup](sendspin-targets.md). |
| Bluetooth proxy | Optional. Scans while Encore is visible. It doesn't connect to Bluetooth devices. | Optional. Supports scanning and connections on supported hardware. |
| Light readings | **Illuminance** appears in Home Assistant if Android exposes a light sensor. | No light sensor. |
| Home screen and dashboards | [Make Encore the Android Home app](../devices/android-generic/README.md#optional-use-encore-as-your-home-screen) or [choose Home Assistant dashboards](../devices/android-generic/README.md#optional-show-a-home-assistant-dashboard). | No screen. |

Intercom needs a compatible Voice Incubator app.

## Protocol compatibility

**Encore supports Voice Incubator protocol 3** on Echo Dot and compatible
Android displays. Use Voice Incubator 0.3.5 or newer for 48 kHz replies. Encore
uses 16 kHz with older versions or when Android can't open a 48 kHz voice track.
The microphone still records at 16 kHz. No setting is required. We test the
older protocol with Incubator 0.3.2 (`38b573b`) in the
[native lab](../lab/incubator/README.md).

- [Protocol 3](https://github.com/OHF-Voice/firmware-voice-incubator/blob/ecfad0eea7d46bb56a7b649148a8bf777313be49/PROTOCOL.md#config), first shipped in [app 0.3.5](https://github.com/OHF-Voice/voice-incubator/releases/tag/v0.3.5),
  lets a satellite offer playback rates in `HELLO.output_sample_rates`. Voice PE
  firmware [`ecfad0e`](https://github.com/OHF-Voice/firmware-voice-incubator/blob/ecfad0eea7d46bb56a7b649148a8bf777313be49/components/voice_incubator/voice_incubator.cpp#L880-L906)
  accepts 16 kHz and its configured 48 kHz speaker rate. Encore can also accept
  24 kHz so a server can send Kokoro's native rate. Biscuit upsamples 16 and
  24 kHz to the 48 kHz mixer clock and passes 48 kHz through. Android offers
  24 and 48 kHz independently after checking that it can open each exact-rate
  voice track without playing or recording. TCP `HELLO` stays protocol 2 when
  neither optional rate works; device discovery still reports protocol 2.
- Every native connection starts at 16 kHz. Only its first `CONFIG` before
  playback can select an advertised rate. The upstream app at
  [`4499cde`](https://github.com/OHF-Voice/voice-incubator/blob/4499cde3750faca952aa578f93b375caffb40221/voice_incubator/server.py#L2349-L2353)
  selects 48 kHz when offered and otherwise keeps 16 kHz. To use native 24 kHz,
  the app needs a separate change to choose 24 kHz where advertised, send
  `CONFIG` before audio, and encode **all** `AUDIO_OUT` streams for that
  connection at 24 kHz, including cues, alerts, and intercom. Without that
  change, native replies keep their existing behavior.
- ESPHome WAV announcements need no Home Assistant Core change. HA
  [chooses the first supported format per purpose](https://github.com/home-assistant/core/blob/1395798e2338bd46ee522539f7281b336c44e3b8/homeassistant/components/esphome/media_player.py#L198-L252),
  so Encore keeps 16 kHz first as the default and advertises a single 24 kHz
  announcement format if the host supports it. Otherwise HA requests 16 kHz.
  The WAV header controls playback, so direct 16, 24, or 48 kHz mono PCM16 URLs
  also work when the host supports that rate. The encrypted ESPHome and native
  TCP regressions check negotiation and PCM delivery, and the clocked mixer
  test checks 24 kHz pitch and drain timing. These are software checks, not
  physical speaker or Android route measurements.
- The later [Voice PE wake-word optimization](https://github.com/OHF-Voice/firmware-voice-incubator/commit/ecfad0eea7d46bb56a7b649148a8bf777313be49)
  uses ESP32-S3 instructions. Encore uses a portable Go loop with independent
  accumulators. `TestPooledFirmwareReference` checks that the outputs match.
  The [app's weight alignment change](https://github.com/OHF-Voice/voice-incubator/commit/09c771205979ae2a84ce625b03d88d12ef6d9bc5)
  keeps the existing MixedNet `MNB1` format and needs no Encore decoder change.

## A turn from wake to reply

1. Incubator sends compatible microWakeWord models in MixedNet format. Encore
   runs them on the device. It doesn't send audio while waiting for a wake word.
   Live Monitor can stream mic audio when you request it.
2. When Encore hears the wake word, it sends a score and a short clip of what
   it heard. If Incubator rejects the wake or picks another room, Encore goes
   back to waiting without disconnecting.
3. Encore plays Incubator's reply and shows the text on devices with a screen.
   You can get timer alerts and announcements between requests.
4. If Incubator asks a follow-up, answer without saying the wake word again.
   Encore opens the mic without sending audio from before the follow-up. If
   Incubator sends a Stop model, say “Stop” to end a reply or announcement or
   dismiss a ringing alert. Encore recognizes Stop on the device.

## Timers and mic mute

On an Android display, tap the countdown on the dashboard to see your timers.
The list opens when an alert rings. Use **Stop alert** on the display or the
Dot's **Action** button to dismiss the ring without turning the mic on. Muting
the mic doesn't silence a ring.

### Timer protocol details

Incubator [sends up to six running countdowns](https://github.com/OHF-Voice/voice-incubator/blob/38b573b13a92f0654b24611a3a6355c8e8c4d5c3/voice_incubator/timers.py#L358-L393)
with no IDs or names in the base protocol. The same data drives
[Voice PE's LEDs](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L1168-L1184).
It doesn't include paused timers or upcoming alarms. Encore waits for
`timer_ringing` before showing an alert. It uses the label and count if supplied.

Encore ignores Stop for a ring it knows has ended or changed. The
[`stop_timer` event](https://github.com/OHF-Voice/voice-incubator/blob/38b573b13a92f0654b24611a3a6355c8e8c4d5c3/voice_incubator/server.py#L2049-L2053)
doesn't identify which ring the user saw. If a new ring starts before Stop
reaches Incubator, Incubator may dismiss the new one. It can
[dismiss the same timers in other rooms](https://github.com/OHF-Voice/voice-incubator/blob/38b573b13a92f0654b24611a3a6355c8e8c4d5c3/voice_incubator/server.py#L4474-L4486)
without touching unrelated countdowns. To avoid the race, Incubator would need
to send a separate ID for each ring and check that ID when it receives Stop.

If Android loses audio focus or denies it, Encore silences the ring on that
device without dismissing the alert. If an announcement overlaps a ring while
the mic is muted, Encore drops audio it can't identify as the ring. **Stop alert**
stays available in both cases.

To check this on devices, start several timers and let one ring in two rooms.
Test mute and dismissal, then check the remaining countdowns. Interrupt Android
audio focus and confirm the other room keeps ringing. Trigger a timer during an
announcement with the mic muted and check that only identifiable ring audio plays.

## Comparison with Voice PE

We compared Encore with the Incubator firmware for Home Assistant Voice
Preview Edition at
[`8ba314e`](https://github.com/OHF-Voice/firmware-voice-incubator/tree/8ba314e68ff4a23b5c08b78fa21926104bbabba2).
The lab uses
[Incubator app revision `38b573b`](https://github.com/OHF-Voice/voice-incubator/blob/38b573b13a92f0654b24611a3a6355c8e8c4d5c3/voice_incubator/server.py#L2760-L2775)
to verify wakes and pick the answering satellite. This
comparison comes from source; it does not compare the devices' audio, lights,
or physical controls.

| Behavior | Voice PE reference | Encore's choice |
| --- | --- | --- |
| Wake and room selection | [The firmware receives models from the app and starts a candidate from local detection](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/components/voice_incubator/voice_incubator.cpp#L547-L604). | Same split: local detection, upstream verification and election. Screens can distinguish a tentative wake from an accepted one. |
| Follow-up | [The app requests a new, zero-pre-roll turn when unmuted](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L1235-L1245). | Same wake-free handoff, but Encore only accepts it for a current accepted response with no output still open. A late or early event shouldn't open the mic unexpectedly. |
| Stop and timeout | [Voice PE arms Stop when responding](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L1215-L1233) and can [cancel on the same socket](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/components/voice_incubator/voice_incubator.cpp#L752-L779). At [`ecfad0e`](https://github.com/OHF-Voice/firmware-voice-incubator/blob/ecfad0eea7d46bb56a7b649148a8bf777313be49/components/voice_incubator/voice_incubator.cpp#L207-L216), its 30-second watchdog runs from call start regardless of progress. | Stop cuts off the current reply; it can also dismiss alerts. Encore starts with a 30-second deadline. Each forward milestone of an accepted turn (`processing`, `recognized`, `responding`) gives the next stage 30 seconds of its own so earlier work cannot cut it short. The app can skip a stage. Duplicates, late earlier events and captions don't renew the deadline. During playback, the last audio block the speaker accepts sets a new 30-second deadline. On Stop or timeout, Encore retires the voice connection so stale audio or events can't affect the next turn. The independent management connection stays up. |
| Mic mute and ringing | Voice PE [mutes capture](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L272-L295), [shows the ring and mute together](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L1443-L1464), and [lets the center button dismiss the ring](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/devices/voice-pe.yaml#L413-L449). The app sends `timer_ringing` for countdowns, scheduled alarms and timed reminders. | Same separation for alert playback and mic privacy. Mute cancels an active voice turn as above, so an alert cannot use a retiring connection where old PCM is still untagged. Verify by muting before and during a ring, checking that only explicit Stop sends `stop_timer`, and confirming Action/touch Stop never starts capture. |
| Monitoring and intercom | [The protocol has separate monitoring and intercom modes](https://github.com/OHF-Voice/firmware-voice-incubator/blob/8ba314e68ff4a23b5c08b78fa21926104bbabba2/PROTOCOL.md#monitoring-and-the-intercom); Voice PE can report wake scores without answering. | Encore also keeps monitor detections from starting calls. It requires the host to confirm the recording indicator before sending fresh audio, never includes pre-roll, and doesn't revive a previous stream after privacy or connection loss. Targets only advertise the routes they implement. |

See the [foundation notes](foundation.md#single-backend-packages-and-common-controls)
for the safety rationale, pinned companion-app paths, and regression checks.

The Incubator app at `4499cde` sends
[`processing`](https://github.com/OHF-Voice/voice-incubator/blob/4499cde3750faca952aa578f93b375caffb40221/voice_incubator/server.py#L3435-L3451)
as recognition starts and
[`recognized` and `responding`](https://github.com/OHF-Voice/voice-incubator/blob/4499cde3750faca952aa578f93b375caffb40221/voice_incubator/server.py#L3540-L3567)
as it prepares the answer. These are milestones, not heartbeats. On a test
satellite, space the milestones and first reply audio less than 30 seconds apart
but let the call run past the original deadline. Check that playback finishes
and the app hangs up normally. Then stall the call after a milestone and send
duplicates or earlier milestones. The device should send `CALL_END(timeout)`
30 seconds after the last forward milestone. Close the connection during
processing to check that recovery doesn't wait for the deadline.
