# Sendspin music on Encore

Encore's Android and Biscuit ARM64 packages include a Sendspin player for Music
Assistant, on by default for fresh installs. Voice still uses Incubator, and
Bluetooth proxying is unchanged.
Use Music Assistant and its Home Assistant integration for queues, providers and
groups. Encore does not expose a duplicate ESPHome music player or implement
"play music here" room targeting.

| Target | Setup | Output |
| --- | --- | --- |
| [Android](../devices/android-generic/README.md#set-up-the-app) | Leave music on during tablet setup, or change it later in ESPHome or Satellite settings. | Pinned SendspinDroid player and separate synchronized AudioTrack. |
| [Biscuit](../devices/biscuit/README.md#sendspin-music) | Leave **Sendspin music** on in the device's ESPHome controls. | Static AArch64 Sendspin companion, versioned Unix socket, and shared ALSA mixer with separate voice and music queues. |

Both require a server that supports the encrypted Sendspin protocol and pairing.
Once enabled, each player automatically browses for a single compatible server
via local mDNS. If there are zero or multiple compatible advertisements, it
waits and retries rather than guessing. Android can override discovery in its
local Satellite settings by specifying a server address. Biscuit is discovery-only,
and ESPHome does not expose a Sendspin address setting.
Discovery identifies endpoints, not trusted servers. Neither player enables
plaintext or guest playback. Turning music off does not remove trust; use the
target's explicit revoke operation to remove trust and rotate the pairing token.
On either device, **Sendspin music** in the Home Assistant ESPHome device's
configuration stops the player when turned off. Turning it back on reconnects
using existing trust or lets Music Assistant pair automatically if needed.
There is no separate pairing button.

On the tablet, this setting is labeled **Media player**; the ESPHome name stays
unchanged to preserve the Home Assistant entity. The tablet supports Sendspin and
experimental Google Cast playback from YouTube Music.

Android's Cast lifecycle is gated on both **Media player** being enabled and an
authorized receiver being supplied to `EncoreService`. With **Media player** on, the
tablet imports the device-authentication bundle that the
[Cast Audio Receiver Lab](https://github.com/Allcrafter1/cast-audio-receiver-lab)
observed and published, advertises itself as a Cast audio speaker, and serves the Cast
V2 channel. This is not a Google-approved identity. The bundle replays the responses a
reference receiver produced for one shared Cast device identity, and each response
signs only the short-lived TLS certificate it was recorded with. Google can revoke the
identity, a sender can require responses bound to its challenge, and the stored coverage
ends on 2030-12-06; any of these ends Cast on Encore.

Encore pins the release manifest's hash, checks that the bundle matches the manifest,
verifies every recorded response before serving any of them, and moves to the next
recorded identity as each certificate expires. It does not listen or advertise while
the setting is off, while the bundle cannot be imported or checked, or when no identity
is valid for the tablet's date. The material was not issued to Encore and is not bundled
in the repository or APK; the tablet downloads it once from the lab's separate release
and keeps it privately, and never replaces an existing import on its own.

Source findings, checked against the lab's `2026.09.20` bundle at lab revision
`e56aa32df1` (773 recorded identities, 2026-09-12 through 2030-12-06): every recorded
response verifies with the bundle's device certificate over its own TLS certificate
bytes, the server presents exactly those bytes, and a real Cast sender library
connects and reads the receiver state. Not yet observed on a device: the stock Android Cast sender accepting the tablet, and DNS-SD
discovery through Android's registrar.

### Cast from YouTube Music on Android

With **Media player** on, put the tablet and phone on the same trusted LAN, then
select the tablet from the stock Android YouTube Music app's Cast picker. Neither
Home Assistant, Music Assistant nor ESPHome pairing is needed. **Turn off music**
in **Settings → Connection details** stops the Cast session and Sendspin, if running.

Encore advertises the YouTube Music service subtype on its existing speaker identity
and accepts only Cast app `2DB7CC49`. The phone links to Encore's YouTube Music Lounge
screen; the tablet follows the queue and asks YouTube for direct AAC audio. Android
decodes and plays that stream locally. No audio is relayed through the phone, and no
`yt-dlp`, browser runtime, or third-party resolver service is required. The phone's
play, pause, seek, skip and volume reach the receiver; the receiver reports timing and
state from its decoder. Encore's Now Playing controls use the same session and audio
focus. Losing the Cast TCP connection alone does not stop the Lounge session.

This is an experimental integration with undocumented YouTube endpoints. Tracks for
which the direct API returns no playable AAC, including some restricted content, fail
rather than falling back to another extractor. Cast is a LAN control surface; it is not
isolated by Home Assistant pairing. Other Cast applications (including ordinary YouTube),
speaker groups, and Linux do not use this path.

The Music subtype, Cast launch and Lounge handshake follow the
[Vibecast audio receiver](https://github.com/Allcrafter1/vibecast/tree/475562194a9e06fcb1192238c2d6591c6b309e55)
and the lab results above. The Go protocol tests use a simulated sender, Lounge and
decoder reports. Physical acceptance is separate: build and install `android-generic`,
leave both assistant servers off, and confirm the stock app discovers the tablet once,
starts audible music, pauses/resumes, seeks, skips and advances at track end. Change
the volume and wait to check it stays put. Lock the phone, then unlock and reconnect
without replacing the playing session. Finally disconnect from the phone and toggle
**Media player** off on the tablet; audio should stop and service discovery should withdraw.

## Automatic pairing through Home Assistant

Use Home Assistant **2026.11 or newer** and Music Assistant **2.10.9 or newer**
with its **Home Assistant** and **Sendspin** providers enabled. Add Encore to
Home Assistant as an ESPHome device first. The Music Assistant Home Assistant
provider must be connected to that same Home Assistant with admin access.
Leave music enabled on Encore. No Music Assistant **Start setup**, USB console,
or token entry is needed. The player may take a moment to appear while Home
Assistant refreshes the device's capabilities.

Encore uses the [ESPHome 2026.11 native API](https://github.com/esphome/esphome/blob/1feda1bcaa861a5f2e933f2c65d599e44f4b132b/esphome/components/api/api_connection.cpp):
it reports the Sendspin client ID and answers token requests only over the
ESPHome connection authenticated with the device's provisioned Noise key.
Music Assistant requests the token from Home Assistant when that client appears
unpaired, then establishes separate Sendspin trust. Discovery never carries the
token. Encore withholds it when music is off; the token itself is reusable until
revoked, not a disposable PIN. Avoid verbose protocol logging during pairing.
Manual token entry remains a fallback for older or standalone servers that
support encrypted Sendspin but not the Home Assistant handoff.

### Device name, announcements, and area

Pairing and ESPHome matching are separate. Like [ESPHome's Sendspin hub at
`1feda1b`](https://github.com/esphome/esphome/blob/1feda1bcaa861a5f2e933f2c65d599e44f4b132b/esphome/components/sendspin/sendspin_hub.cpp),
Encore reports the device MAC and hardware labels in the Sendspin hello. Each
target supplies its identity to the shared ESPHome adapter; Sendspin reuses the
resulting name, MAC, manufacturer, model, and installed version. On Android the
MAC is Encore's persisted ESPHome MAC, not the tablet's Wi-Fi MAC.
[Music Assistant 2.10.9](https://github.com/music-assistant/server/blob/2.10.9/music_assistant/providers/sendspin/provider.py)
uses that MAC to look up the ESPHome device's name and its announcement-capable
media player in Home Assistant. It does not replace the encrypted Sendspin client
ID, so existing players can reconnect without re-pairing.

After updating Encore, reconnect the player (turn **Sendspin music** off and
back on if needed). In Music Assistant, check that the existing player shows
the ESPHome device name and the expected hardware; the ESPHome **Announcements**
entity must be available in Home Assistant to use that announcement path.
[Home Assistant 2026.11](https://github.com/home-assistant/core/blob/2026.11.0/homeassistant/components/music_assistant/entity.py)
still registers the Music Assistant player as a separate device. If it still
shows the old labels after Music Assistant has updated them, reload the Home
Assistant Music Assistant integration. Set the player's area to the same one
as the ESPHome device in **Settings → Devices & services → Devices** if you
want both listed in that room.

## Runtime behavior

- Android uses the clock page for Now Playing, with the time, large album art
  when supplied, and transport controls. Swiping from full Now Playing to a
  dashboard shows the floating player. Encore returns to the clock after 30
  seconds without touch only while music is playing with audio focus.
  Minimize keeps the floating player over every page and turns off idle return
  until expanded. Voice and timer panels take priority. Stop restores the
  plain clock and removes the floating player.
- On Biscuit, Action pauses authenticated Sendspin playback and can resume a
  pause it initiated in the same group. Active voice and ringing timers take
  priority; without active playback or a pause to resume, Action still starts
  voice when idle. These device interactions add no ESPHome entities.
- Both targets expose **Sendspin music** as an ESPHome configuration switch,
  but in Home Assistant, queue and playback controls belong to the Music
  Assistant player rather than the ESPHome device.
- Music remains timed while voice attenuates it to 20% of the current music gain.
  Voice activity includes listening, processing, response drain, follow-up,
  announcements and ringing timers. Countdown alone does not duck. Local voice
  activity never pauses a Music Assistant group.
- Android's Now Playing Stop silences music locally and also requests a group
  Stop if the server supports it. Android's voice Stop affects only the current
  voice turn; Biscuit's Action also silences local music when canceling voice
  or a timer. Voice completion and privacy release do not resume locally
  stopped music. On Biscuit, start or resume the queue in Music Assistant and
  press Action while it is playing if local sound is still stopped.
  Voice output drain never waits for the music queue. Biscuit's ALSA driver
  cannot atomically stop and snapshot DMA; if a voice cancellation drops shared
  DMA, music discards uncertain frames and renegotiates instead of replaying them.
- The device players do not package the [virtual lab](../lab/sendspin/README.md)'s
  HTTP PCM sink or loopback controls. That lab tests real Music Assistant queue
  behavior and voice policy with virtual audio, not speaker output on a device.

## Hardware qualification still required

Cross-builds, protocol checks, and rendered Android tests do not qualify a
physical speaker route. Qualify each target independently on its exact build:

- Test real format negotiation, latency, CPU/RAM, underruns, speaker quality,
  output route loss, network recovery, and music/voice/BLE coexistence.
- Exercise local Stop, privacy release, changes to volume while ducked, disable
  during playback, and a timer Stop followed by another Incubator turn. Verify
  trust and settings survive restart and a signed update.
- On Android, test foreground/background restrictions, headphone and Bluetooth
  transitions, microphone and speaker concurrency, and AEC over music. Do not
  assume an available Android audio effect proves cancellation quality.
- On Biscuit, measure ALSA consumed-frame timing and shared-DMA recovery on the
  Dot. Negotiating stereo PCM does not make its single speaker stereo.
- Measure two real devices together for acoustic alignment. Group scheduling,
  physical synchronization and Music Assistant-managed announcements are separate
  checks. Wake-over-music is not qualified on either target.
