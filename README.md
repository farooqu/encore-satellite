# Encore Satellite

Encore is an open-source bridge that lets an Android display or an older Echo
work as a voice satellite. Encore listens for your wake word and plays replies
on the device. [Voice Incubator](https://github.com/OHF-Voice/voice-incubator)
handles the conversation, and Home Assistant runs the actions you ask for.
Manage voice commands in Voice Incubator and automations in Home Assistant.

[Choose your device and install Encore](#choose-your-device).

## What you can do

Encore supports [Voice Incubator protocol 3](docs/voice-experience.md#protocol-compatibility).
Use Voice Incubator 0.3.5 or newer for 48 kHz replies on devices that can play
them. Older versions still work at 16 kHz.

- **Start with a wake word.** Assign one in Voice Incubator, then say it to make
  a request. Answer follow-up questions without repeating the wake word, set
  timers, and say “Stop” to end a reply or dismiss a ringing alert when Voice
  Incubator has enabled Stop.
- **See when Encore is listening.** Android shows the conversation over a
  clock or Home Assistant dashboard. On Echo Dot, watch the light ring.
- **Use Voice Incubator's voice tools.** Live Monitor, voice enrollment,
  wake-word training, and intercom run through Voice Incubator. Encore provides
  the microphone and speaker.

### Optional extras

- **Sendspin player.** Turn **Sendspin music** on or off. Play music, manage
  queues, and group speakers in [Music Assistant](docs/sendspin-targets.md).
  Use [Voice Incubator's music commands](docs/sendspin-targets.md#play-music-by-voice)
  to ask for music on your chosen player.
- **Bluetooth proxy.** Turn it on or off on supported devices. Android can
  pass nearby Bluetooth broadcasts to Home Assistant but can't connect to the
  devices it sees.
- **Light sensor.** Home Assistant shows an **Illuminance** reading if Android
  makes the device's light sensor available.
- **Android Home screen and dashboards.** [Make Encore your Home app](devices/android-generic/README.md#optional-use-encore-as-your-home-screen),
  or keep your current launcher. You can also [sign in to Home Assistant and
  choose dashboards](devices/android-generic/README.md#optional-show-a-home-assistant-dashboard).

Home Assistant can also send spoken announcements to Encore without Sendspin.

## What Encore doesn't do

Encore requires Voice Incubator for voice. You can't connect it to a Home
Assistant Assist pipeline on its own or use it for Alexa services.

Sendspin handles music playback. Encore doesn't act as a Sonos player, music
server, or Bluetooth speaker.

## Why Encore exists

I built Encore to use Home Assistant voice on screens and speakers I owned.
I want to set up the device once and manage voice and automations in Home
Assistant and Voice Incubator.

I use Home Assistant Voice Preview Edition (Voice PE) as the reference for how
Encore should behave. I follow the stock Voice PE firmware as well as the
Voice Incubator firmware and protocol for Voice PE. I'd rather see new voice
features land in Home Assistant or Voice Incubator, where other devices can
use them. I'll add things like a light sensor or Bluetooth proxy if Home
Assistant can use them without giving you another place to manage them.
As Home Assistant Core takes on more of the voice features from Incubator,
I may change which one Encore connects to.

[Compare voice features by device](docs/voice-experience.md#controls-and-features-by-device).

## Choose your device

I tested Encore on my own devices. Check your device guide for OS
requirements and limits, including Bluetooth and updates.

| Tested device | What you need and where to start |
| --- | --- |
| Meta Portal (2nd gen, 10-inch) | [Install the Android app over USB](devices/android-generic/README.md#meta-portal-2nd-gen-10-inch) the first time. |
| Amazon Echo Spot (1st gen, Rook) | [Install the Android app](devices/android-generic/README.md#amazon-echo-spot-1st-gen-rook) on Amazon-OSS LineageOS 18.1, not stock Fire OS. |
| Amazon Echo Dot (2nd gen, Biscuit) | [Install from TWRP recovery](devices/biscuit/INSTALL.md). You need an unlocked Dot. A clean install erases its saved setup and internal storage. |

Encore also opened to the pairing screen on a
[Samsung Galaxy Tab A7 Lite](devices/android-generic/README.md#samsung-galaxy-tab-a7-lite).
For other ARM Android tablets, see the [Android display requirements](devices/android-generic/README.md#before-you-start).

## Before you start

- A working [Home Assistant](https://www.home-assistant.io/installation/)
  setup with administrator access. Use Home Assistant Core **2026.10.4 or newer**
  for first-time ESPHome pairing. Home Assistant creates the encryption key for you.
- [Voice Incubator](https://github.com/OHF-Voice/voice-incubator) installed and
  connected to Home Assistant. Add Encore in Voice Incubator as well as in Home
  Assistant.
- A trusted local network that lets Encore, Home Assistant, and Voice Incubator
  reach one another. Encore doesn't encrypt voice traffic or check who connects
  to its voice port. Don't forward that port or expose it to the internet.

A dashboard and Music Assistant are optional.

## Release channels

The first Stable releases cover the Android display app and the Echo Dot
(2nd gen).

Use **Stable** for regular use when it is available. I keep the number of
changes in each Stable release small.

**Dev** is my working channel. I use it to try changes as I make them. GitHub
marks Dev builds **Pre-release**.

[Downloads](https://github.com/farooqu/encore-satellite/releases)

## Feedback

I’d like to hear what works on your device and what doesn’t.
[Share feedback or report a problem on GitHub](https://github.com/farooqu/encore-satellite/issues).
Include your device model and Encore version if you can.

Encore is an independent project. See [credits](ACKNOWLEDGEMENTS.md),
[license](LICENSE), and [technical notes on voice compatibility](docs/voice-experience.md).
