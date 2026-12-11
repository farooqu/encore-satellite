# Sendspin music on Encore

Use Music Assistant to play music on an [Android display](../devices/android-generic/README.md)
or [Echo Dot (2nd gen) running Encore ARM64](../devices/biscuit/INSTALL.md).
Fresh installs start with **Sendspin music** on. Choose the player and manage
queues or groups in Music Assistant. Encore doesn't add a separate ESPHome
music player.

## Automatic pairing through Home Assistant

You need Home Assistant **2026.11 or newer** and Music Assistant **2.10.9 or newer**.

1. Add Encore as an ESPHome device in Home Assistant.
2. Enable the **Home Assistant** and **Sendspin** providers in Music Assistant.
   Connect its Home Assistant provider to the same Home Assistant instance
   with admin access.
3. Leave **Sendspin music** on in the Encore device's ESPHome settings. Wait for
   Encore to appear in Music Assistant, then choose it as your player. You don't
   need to open **Start setup** or copy a pairing token for this setup.

### Find the player

Encore looks for one compatible server on your local network. If it finds none
or more than one, it waits and checks again. On Android, use **Specify server**
in Encore's connection settings if discovery fails. The Dot needs discovery;
Home Assistant has no setting for a Sendspin server address.

Encore requires encrypted pairing and blocks guest playback. For an older or
standalone encrypted server that can't pair through Home Assistant, see the
[Android token steps](../devices/android-generic/ADVANCED.md#detailed-setup-dashboards-and-music)
or the [Echo Dot token steps](../devices/biscuit/README.md#sendspin-music).
Keep the token private. Turning music off stops playback without forgetting
paired servers. Revoke trust on the device to forget those servers and change
the token.

### Pairing and tokens

Encore uses the [ESPHome 2026.11 native API](https://github.com/esphome/esphome/blob/1feda1bcaa861a5f2e933f2c65d599e44f4b132b/esphome/components/api/api_connection.cpp)
to share its Sendspin client ID and answer token requests over the ESPHome
connection with the device's Noise key. Music Assistant asks Home Assistant for
the token, then pairs with the player over Sendspin. Encore doesn't send the
token in discovery or while music is off. You can reuse the token until you
revoke trust. Avoid verbose protocol logging during pairing.

### Device name, announcements, and area

Encore tells Music Assistant the device's name and hardware details. Like
[ESPHome's Sendspin hub at `1feda1b`](https://github.com/esphome/esphome/blob/1feda1bcaa861a5f2e933f2c65d599e44f4b132b/esphome/components/sendspin/sendspin_hub.cpp),
Encore sends the same MAC address, name, manufacturer, model, and installed
version it uses for ESPHome. On Android, it uses Encore's saved ESPHome MAC
address instead of the tablet's Wi-Fi address.
[Music Assistant 2.10.9](https://github.com/music-assistant/server/blob/2.10.9/music_assistant/providers/sendspin/provider.py)
uses that address to find the device and its **Announcements** player in Home
Assistant. The pairing ID stays the same, so you don't need to pair again.

If Music Assistant shows an old name after an Encore update, turn **Sendspin
music** off and back on to reconnect. Check the name in Music Assistant. If
Home Assistant still shows the old name, reload its Music Assistant integration.
To send announcements, check that Home Assistant lists **Announcements** under
the ESPHome device.
[Home Assistant 2026.11](https://github.com/home-assistant/core/blob/2026.11.0/homeassistant/components/music_assistant/entity.py)
lists the Music Assistant player and the ESPHome device separately. To group
them in the same room, give them the same area under **Settings → Devices &
services → Devices**.

## Play music by voice

In Voice Incubator, add **Play music** for **in this satellite's area** from
the Music command library. On the satellite's page, check that **Music** shows
the player you want. Then say your wake word followed by a request such as
“play jazz.” You don't have to name the room. Voice Incubator chooses the
satellite's player or a player in its area. Music Assistant sends the audio
to Encore when Encore is the target.

See [Music in the Voice Incubator guide](https://github.com/OHF-Voice/integration-voice-incubator/blob/main/GUIDE.md#music)
for player and area setup and the other music commands.

## Runtime behavior

- **Android:** The clock page shows **Now Playing** during playback. Swipe to
  a dashboard to show the floating player. If music keeps playing with audio
  focus, Encore returns to the clock after 30 seconds without a touch. Tap
  **Minimize** to keep the floating player and turn off that return. Voice and
  timer panels take priority. The music **Stop** button clears the player and
  asks to stop the group if the server supports it. The tablet plays again when
  Music Assistant starts a stopped or paused group. Microphone privacy and
  headphone disconnects still require local **Play**. Voice Stop ends the voice turn.
- **Echo Dot:** During playback, **Action** can pause a group or resume a pause
  it started in that group. Voice turns and ringing timers take priority over
  music. Dismissing either can silence music on the Dot. If the queue is
  playing but the Dot is silent, press **Action** again to resume local sound.
- **Voice over music:** Encore lowers music to 20% of its current volume during
  a voice turn, intercom, announcement, or ringing timer. Passive monitoring,
  including Live Monitor and Teach Wake Word, leaves music at its selected
  volume, as does a running countdown. This matches when
  [Voice PE at `ecfad0e`](https://github.com/OHF-Voice/firmware-voice-incubator/blob/ecfad0eea7d46bb56a7b649148a8bf777313be49/devices/voice-pe.yaml#L1010-L1027)
  lowers music. Voice activity doesn't pause the Music Assistant group or
  restart local playback after you stop music or turn off mic privacy.

Android plays music on a separate audio track. The Dot uses a shared Linux
audio mixer with separate voice and music queues. If stopping voice clears
the hardware buffer, the Dot reconnects the music stream rather than replay
audio it might have played. Voice playback doesn't wait for the music queue.
