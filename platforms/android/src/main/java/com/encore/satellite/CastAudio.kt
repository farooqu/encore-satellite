package com.encore.satellite

import android.content.Context
import android.media.AudioAttributes
import android.media.MediaPlayer
import android.net.Uri
import android.os.PowerManager
import org.json.JSONObject

/** Android output for the Cast app. All calls and decoder callbacks run on main. */
internal class CastAudio(private val context: Context) {
    private var decoder: MediaPlayer? = null
    private var prepared = false
    private var started = false
    private var buffering = false
    private var failure = false
    private var completed = false
    private var seeking = false
    private var appliedSeek = -1L
    private var gain = -1f
    private var generation = 0L
    private var source = ""
    private var desired = JSONObject()

    val wantsPlayback: Boolean get() = desired.optBoolean("playing")
    val ownsPlayback: Boolean get() = wantsPlayback || source.isNotEmpty()

    /** Returns true for a new play intent, including replay after losing focus. */
    fun read(snapshot: String): Boolean {
        val previous = desired
        desired = JSONObject(snapshot)
        val next = desired.optLong("generation")
        val url = desired.optString("url")
        val playIntent = wantsPlayback && (next != generation || !previous.optBoolean("playing") ||
            previous.optLong("playIntent") != desired.optLong("playIntent"))
        if (next == generation && url == source) return playIntent
        release()
        generation = next
        source = url
        if (url.isEmpty()) return playIntent

        runCatching {
            val player = MediaPlayer()
            decoder = player
            player.setAudioAttributes(AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA)
                .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC).build())
            player.setWakeMode(context, PowerManager.PARTIAL_WAKE_LOCK)
            player.setOnPreparedListener { if (it === decoder) prepared = true }
            player.setOnCompletionListener {
                if (it === decoder && !seeking) {
                    completed = true
                    started = false
                }
            }
            player.setOnSeekCompleteListener { if (it === decoder) seeking = false }
            player.setOnErrorListener { value, _, _ ->
                if (value === decoder) failure = true
                true
            }
            player.setOnInfoListener { value, what, _ ->
                if (value === decoder) when (what) {
                    MediaPlayer.MEDIA_INFO_BUFFERING_START -> buffering = true
                    MediaPlayer.MEDIA_INFO_BUFFERING_END -> buffering = false
                }
                false
            }
            player.setDataSource(context, Uri.parse(url), mapOf("User-Agent" to "com.google.android.youtube/20.10.38"))
            player.prepareAsync()
        }.onFailure { failure = true }
        return playIntent
    }

    fun output(allowed: Boolean, duck: Boolean, report: (Long, Long, String, Long) -> Unit) {
        if (source.isEmpty()) return
        val seek = desired.optLong("seek")
        val player = decoder
        var position = -1L
        val state = when {
            failure || player == null -> "ERROR"
            !prepared -> if (wantsPlayback) "BUFFERING" else "PAUSED"
            else -> runCatching {
                if (appliedSeek != seek && !seeking) {
                    val target = desired.optLong("positionMs")
                    // A command may supersede completion before this tick has reported it.
                    if (appliedSeek >= 0 || target != 0L) {
                        completed = false
                        seeking = true
                        player.seekTo(target, MediaPlayer.SEEK_CLOSEST)
                    }
                    appliedSeek = seek
                }
                val nextGain = desired.optDouble("volume", 0.0).toFloat() * if (duck) 0.2f else 1f
                if (gain != nextGain) {
                    player.setVolume(nextGain, nextGain)
                    gain = nextGain
                }
                val play = wantsPlayback && allowed && !completed && !seeking
                if (play != started) {
                    if (play) player.start() else player.pause()
                    started = play
                }
                if (!seeking) position = player.currentPosition.toLong()
                when {
                    completed -> "ENDED"
                    !wantsPlayback || !allowed -> "PAUSED"
                    seeking || buffering || !player.isPlaying -> "BUFFERING"
                    else -> "PLAYING"
                }
            }.getOrElse { failure = true; "ERROR" }
        }
        report(generation, seek, state, position)
    }

    fun presentation(): MusicState? = if (!ownsPlayback || failure || completed) null else MusicState(
        enabled = true,
        status = if (prepared && !buffering) "YouTube Music" else "YouTube Music · Buffering",
        title = desired.optString("title").ifEmpty { "YouTube Music" },
        artist = desired.optString("artist"),
        playing = wantsPlayback,
        groupPlayback = if (wantsPlayback) "playing" else "paused",
        commands = listOf("play", "pause", "stop", "next", "previous"),
        isCast = true,
    )

    fun close() { read("{}") }

    private fun release() {
        decoder?.release()
        decoder = null
        prepared = false
        started = false
        failure = false
        completed = false
        buffering = false
        seeking = false
        appliedSeek = -1
        gain = -1f
    }
}
