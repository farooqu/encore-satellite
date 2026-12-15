package com.encore.satellite

// Capture and AEC3 use 16 kHz mono. Track positions are in native output frames;
// both clocks use CLOCK_MONOTONIC, not wall time or time since the last write.
internal const val VOICE_FRAME_NS = 62_500L
internal const val AEC_BLOCK_BYTES = 320

internal class VoiceReference {
    // At 24 kHz a native frame covers two ticks and an AEC frame covers
    // three. At integer ratios one tick is one native frame, as before.
    private class Track(val stride: Int, val frameWidth: Int = 1) {
        val pcm = ShortArray(16_000 * stride / frameWidth)
        val blockFrames = 160 * stride / frameWidth
        var written = 0L
        var head = 0L
        var floor = 0L
        var anchorFrame = 0L
        var anchorTime: Long? = null
        var hardwareAnchor = false
        var route: Int? = null
        var underruns = 0
        var clockLost = false

        fun copyAt(start: Long, block: ByteArray, advancing: Boolean): Boolean {
            if (clockLost) return false
            val time = anchorTime ?: return written == floor || (!advancing && head == 0L)
            val first = anchorFrame * frameWidth + Math.floorDiv((start - time) * stride, VOICE_FRAME_NS)
            val earliest = maxOf(floor, written - pcm.size)
            // Allow one block of observation jitter, but don't extrapolate a
            // stalled track through an arbitrarily long queued span.
            if (advancing && head < written && first >= (head + blockFrames) * frameWidth) return false
            for (i in 0 until block.size / 2) {
                val frame = first + i * stride
                val from = maxOf(frame, earliest * frameWidth)
                val end = minOf(frame + stride, head * frameWidth)
                if (from < end) {
                    // Box-filter into the 16 kHz AEC3 clock, weighting the
                    // overlap when the window splits a native frame.
                    // Do not include any tail the AudioTrack still has queued.
                    var sum = 0
                    for (tick in from until end) sum += pcm[(tick / frameWidth % pcm.size).toInt()]
                    val sample = sum / stride
                    block[i * 2] = sample.toByte()
                    block[i * 2 + 1] = (sample shr 8).toByte()
                }
            }
            // Crossing the start of a segment is zero-padded. Crossing PCM
            // that belonged to this segment but aged out is not recoverable.
            return earliest == floor || first + block.size / 2 * stride <= floor * frameWidth || first >= earliest * frameWidth
        }
    }

    private var track = Track(1)
    private var retired: Track? = null
    private var retiredUntil = Long.MIN_VALUE
    private var quietUntil = Long.MIN_VALUE

    var generation = 0L
        private set

    fun startTrack(rate: Int) {
        val stride = if (rate == 24_000) 3 else rate / 16_000
        val frameWidth = if (rate == 24_000) 2 else 1
        if (stride != track.stride || frameWidth != track.frameWidth) track = Track(stride, frameWidth)
    }

    fun accepted(pcm: ByteArray, offset: Int, count: Int, channels: Int = 1, sampleBytes: Int = 2) {
        val frameBytes = channels * sampleBytes
        for (i in offset until offset + count - frameBytes + 1 step frameBytes) {
            // Packed signed PCM is little endian. Keep the high 16 bits before downmixing.
            val left = pcm16(pcm, i + sampleBytes - 2)
            val mono = if (channels == 1) left else (left + pcm16(pcm, i + frameBytes - 2)) / 2
            track.pcm[(track.written % track.pcm.size).toInt()] = mono.toShort()
            track.written++
        }
    }

    fun observe(head: Long, now: Long, route: Int?, underruns: Int, timestamp: Pair<Long, Long>?, gain: Float = 1f) {
        val t = track
        val lastHead = t.head
        if (t.clockLost) return
        if (head < lastHead) {
            // A driver reset/wrap cannot be mapped back to queued frames.
            // Do not assume the old queue belongs to the new clock.
            t.clockLost = true
            retired = null
            invalidate(now)
            return
        }
        t.head = minOf(head, t.written)
        // AudioTrack gain applies at presentation, including to already queued PCM.
        if (gain != 1f) for (frame in maxOf(lastHead, t.written - t.pcm.size) until t.head) {
            val index = (frame % t.pcm.size).toInt()
            t.pcm[index] = (t.pcm[index] * gain).toInt().toShort()
        }
        val hardware = timestamp?.takeIf { (frame, time) ->
            frame > 0 && frame in t.floor..minOf(t.head + t.blockFrames, t.written) && now - time in 0..150_000_000L
        }
        val nextFrame = hardware?.first ?: t.head
        val nextTime = hardware?.second ?: now
        val acquiringHardware = hardware != null && !t.hardwareAnchor
        val clockJump = t.anchorTime?.let {
            val elapsed = (nextFrame - t.anchorFrame) * VOICE_FRAME_NS * t.frameWidth / t.stride
            (t.head > lastHead || acquiringHardware) && kotlin.math.abs(nextTime - it - elapsed) > 35_000_000L
        } ?: false
        // An underrun after the whole queue played must not erase its echo tail.
        val underrunWithQueuedPcm = underruns != t.underruns && t.head < t.written
        if (lastHead > 0 && (route != t.route || underrunWithQueuedPcm || (clockJump && !acquiringHardware))) {
            // The old mapping must not stretch through a route transition or
            // through silence inserted by an underrun.
            t.floor = t.head
            t.anchorTime = null
            retired = null
            invalidate(now)
        } else if (clockJump) {
            // The mixer can be far ahead of the speaker. Reset AEC on handoff,
            // but advancing the floor to the mixer would reject the speaker's
            // next timestamps and repeatedly put us back on the mixer clock.
            generation++
        }
        t.route = route
        t.underruns = underruns
        if (t.head > t.floor && (hardware != null || t.head > lastHead)) {
            // No usable hardware timestamp: anchor to the latest advancing
            // playback-head observation. Never advance the anchor on a stall.
            t.anchorFrame = nextFrame
            t.anchorTime = nextTime
            t.hardwareAnchor = hardware != null
        }
    }

    fun flush(now: Long) {
        if (track.written == 0L) return
        if (track.clockLost || track.anchorTime == null) {
            invalidate(now)
        } else if (track.head > track.floor) {
            // Only the played prefix survives flush. AEC3 may still hear it.
            if (retired != null && now < retiredUntil) invalidate(now)
            track.floor = maxOf(track.floor, track.written - track.pcm.size)
            track.written = track.head
            retired = track
            retiredUntil = now + 250_000_000L
        }
        track = Track(track.stride, track.frameWidth)
    }

    private fun invalidate(now: Long) {
        quietUntil = now + 120_000_000L
        generation++
    }

    // False means timing is not usable. The caller must never substitute raw
    // microphone data for an uncleanable block during playback.
    fun render(start: Long, block: ByteArray, advancing: Boolean = true): Boolean {
        block.fill(0)
        if (start >= retiredUntil) retired = null
        if (start < quietUntil) return false
        return (retired?.copyAt(start, block, false) != false) && track.copyAt(start, block, advancing)
    }
}

internal fun pcm16(pcm: ByteArray, offset: Int): Int =
    (pcm[offset].toInt() and 255) or (pcm[offset + 1].toInt() shl 8)

// Owned exclusively by the capture thread (including destruction).
internal class VoiceAec : AutoCloseable {
    private val handle: Long

    init {
        System.loadLibrary("encore_aec")
        handle = create()
        check(handle != 0L) { "AEC3 could not start" }
    }

    fun reset() = check(reset(handle)) { "AEC3 could not reset" }
    fun process(render: ByteArray, capture: ByteArray, primary: ByteArray) =
        check(process(handle, render, capture, primary)) { "Voice processing failed" }

    override fun close() = destroy(handle)

    private external fun create(): Long
    private external fun reset(handle: Long): Boolean
    private external fun process(handle: Long, render: ByteArray, capture: ByteArray, primary: ByteArray): Boolean
    private external fun destroy(handle: Long)
}
