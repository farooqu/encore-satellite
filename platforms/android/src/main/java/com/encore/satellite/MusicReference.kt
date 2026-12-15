package com.encore.satellite

import android.os.Build
import com.sendspindroid.sendspin.audio.AudioSink
import com.sendspindroid.sendspin.createAudioTrackSink

// The omni Portal returned fewer silent microphone blocks during Assistant playback.
internal fun usesAssistantPlayback(manufacturer: String?, device: String?) =
    manufacturer == "Facebook" && device == "omni"

/** Each Sendspin sink has its own hardware clock, including during format handoff. */
internal class MusicReference(private val now: () -> Long = System::nanoTime) {
    private val lock = Any()
    private val sinks = mutableListOf<ReferenceSink>()
    private val scratch = ByteArray(AEC_BLOCK_BYTES)
    private val sum = IntArray(AEC_BLOCK_BYTES / 2)
    private var expiredGeneration = 0L

    fun createSink(rate: Int, channels: Int, bits: Int, bufferSize: Int): AudioSink {
        val sink = createAudioTrackSink(rate, channels, bits, bufferSize,
            assistantPlayback = usesAssistantPlayback(Build.MANUFACTURER, Build.DEVICE))
        return wrap(sink, rate, channels, bits) { sink.routedDeviceId to sink.underrunCount }
    }

    fun wrap(sink: AudioSink, rate: Int, channels: Int, bits: Int, output: () -> Pair<Int?, Int>): AudioSink =
        synchronized(lock) {
            // Also prune when Android AEC owns capture and never calls mix().
            val oldestCapture = now() - 150_000_000L
            sinks.removeAll {
                if (it.releasedUntil > oldestCapture) false else {
                    expiredGeneration += it.reference.generation
                    true
                }
            }
            ReferenceSink(sink, rate, channels, bits / 8, output).also { sinks.add(it) }
        }

    /** Add all rendered music to the existing 16 kHz voice block; clip only once. */
    fun mix(start: Long, block: ByteArray): Pair<Boolean, Long> = synchronized(lock) {
        if (sinks.isEmpty()) return@synchronized true to expiredGeneration
        var usable = true
        var generation = expiredGeneration
        for (i in sum.indices) sum[i] = pcm16(block, i * 2)
        val iterator = sinks.iterator()
        while (iterator.hasNext()) {
            val sink = iterator.next()
            sink.observe()
            generation += sink.reference.generation
            if (start >= sink.releasedUntil) {
                expiredGeneration += sink.reference.generation
                iterator.remove()
                continue
            }
            if (sink.reference.render(start, scratch, advancing = sink.playing)) {
                for (i in sum.indices) sum[i] += pcm16(scratch, 2 * i)
            } else usable = false
        }
        for (i in sum.indices) {
            val sample = sum[i].coerceIn(-32768, 32767)
            block[2 * i] = sample.toByte()
            block[2 * i + 1] = (sample shr 8).toByte()
        }
        usable to generation
    }

    private inner class ReferenceSink(private val sink: AudioSink, rate: Int, private val channels: Int,
        private val sampleBytes: Int, private val output: () -> Pair<Int?, Int>) : AudioSink by sink {
        val reference = VoiceReference().apply { startTrack(rate) }
        var releasedUntil = Long.MAX_VALUE
            private set
        var playing = false
            private set
        private var gain = 1f

        fun observe(outputState: Pair<Int?, Int>? = null) {
            if (!playing) return
            val (route, underruns) = outputState ?: output()
            val timestamp = sink.getTimestamp()?.let { it.framePosition to it.nanoTime }
            reference.observe(sink.playbackHeadPosition.toLong() and 0xffffffffL, now(), route, underruns, timestamp, gain)
        }

        override fun write(buffer: ByteArray, offset: Int, size: Int): Int {
            // The playback thread owns writes and flush. Never hold the reference lock across a blocking write.
            val written = sink.write(buffer, offset, size)
            if (written > 0) synchronized(lock) { reference.accepted(buffer, offset, written, channels, sampleBytes) }
            return written
        }

        override fun setVolume(gain: Float) = synchronized(lock) {
            if (gain != this.gain) observe()
            sink.setVolume(gain)
            this.gain = gain
        }

        override fun play() = synchronized(lock) {
            sink.play()
            playing = true
        }

        override fun pause() = synchronized(lock) {
            val route = if (playing) output() else null
            sink.pause()
            observe(route)
            playing = false
        }

        override fun stop() = synchronized(lock) {
            observe()
            sink.stop()
            playing = false
            reference.flush(now())
        }

        override fun flush() = synchronized(lock) {
            observe()
            sink.flush()
            reference.flush(now())
        }

        override fun release() = synchronized(lock) {
            observe()
            sink.release()
            playing = false
            val time = now()
            reference.flush(time)
            releasedUntil = time + 250_000_000L
        }
    }
}
