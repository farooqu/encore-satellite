package com.encore.satellite

import com.sendspindroid.sendspin.audio.AudioSink
import com.sendspindroid.sendspin.audio.SinkTimestamp
import org.junit.Assert.*
import org.junit.Test

class MusicReferenceTest {
    private var now = 2_010_000_000L
    private val music = MusicReference { now }
    private val start = 2_000_000_000L
    private val block = ByteArray(AEC_BLOCK_BYTES)

    @Test fun onlyOmniPortalsUseAssistantPlayback() {
        assertTrue(usesAssistantPlayback("Facebook", "omni"))
        assertFalse(usesAssistantPlayback("Facebook", "aloha"))
        assertFalse(usesAssistantPlayback("Other", "omni"))
        assertFalse(usesAssistantPlayback("Amazon", "rook"))
    }

    @Test fun acceptedStereoFramesMixAtTheirPresentationTimeWithTheCurrentGain() {
        val output = ClockedSink()
        val sink = music.wrap(output, 48_000, 2, 24) { output.route to 0 }
        sink.play()
        val pcm = stereo24(9000 to 1000, 900 to -1500, 2100 to 900, -600 to -1800, 9000 to -3000, 4800 to 3600,
            27000 to 27000, 27000 to 27000)
        // Skip the prefix, accept six frames, and present only the first three.
        output.accept = 6 * 6
        assertEquals(36, sink.write(pcm, 6, pcm.size - 6))
        output.present(3, start + VOICE_FRAME_NS)
        sink.setVolume(.25f)
        output.present(6, start + 2 * VOICE_FRAME_NS)
        block[0] = 100 // voice at the same presentation time as the first music sample
        assertTrue(music.mix(start, block).first)
        assertEquals(100, pcm16(block, 0)) // (-300 + 1500 - 1200) / 3 + 100
        assertEquals(2850, pcm16(block, 2)) // (750 + 1050 + 6750) / 3
        assertEquals(0, pcm16(block, 4))
    }

    @Test fun muteAffectsAlreadyQueuedPcmAndFlushKeepsOnlyThePlayedTail() {
        val output = ClockedSink()
        val sink = music.wrap(output, 48_000, 2, 24) { output.route to 0 }
        sink.play()
        val pcm = stereo24(*Array(12) { 6000 to -2000 })
        sink.write(pcm, 0, pcm.size)
        output.present(3, start + VOICE_FRAME_NS)
        sink.setVolume(0f)
        output.present(6, start + 2 * VOICE_FRAME_NS)
        sink.pause()
        assertTrue(music.mix(start + 20_000_000L, block).first) // paused with a queued tail
        sink.flush()
        sink.release()
        assertTrue(music.mix(start, block).first)
        assertEquals(2000, pcm16(block, 0))
        assertEquals(0, pcm16(block, 2))
        assertEquals(0, pcm16(block, 4))

        block.fill(0)
        assertTrue(music.mix(now + 250_000_000L, block).first)
        assertTrue(block.all { it == 0.toByte() })
    }

    @Test fun independentTracksAlignAndARouteChangeInvalidatesTheOldReference() {
        val first = ClockedSink()
        val second = ClockedSink()
        for ((output, time) in listOf(first to start, second to start + VOICE_FRAME_NS)) {
            val sink = music.wrap(output, 48_000, 2, 24) { output.route to 0 }
            val pcm = stereo24(*Array(9) { 22000 to 22000 })
            sink.play()
            sink.write(pcm, 0, pcm.size)
            output.present(6, time + 2 * VOICE_FRAME_NS)
        }
        assertEquals(true to 0L, music.mix(start, block))
        assertEquals(22000, pcm16(block, 0))
        assertEquals(32767, pcm16(block, 2))
        assertEquals(22000, pcm16(block, 4))
        first.route++
        first.present(9, start + 3 * VOICE_FRAME_NS)
        block.fill(0)
        assertEquals(false to 1L, music.mix(start + 3 * VOICE_FRAME_NS, block))
    }

    // Nonzero least significant byte verifies packed 24-bit lane selection.
    private fun stereo24(vararg frames: Pair<Int, Int>) = ByteArray(frames.size * 6) { i ->
        val (left, right) = frames[i / 6]
        val sample = if (i % 6 < 3) left else right
        ((sample shl 8 or 0x5a) shr (8 * (i % 3))).toByte()
    }

    private class ClockedSink : AudioSink {
        var accept = Int.MAX_VALUE
        var route = 3
        private var timestamp: SinkTimestamp? = null
        fun present(head: Long, time: Long) { timestamp = SinkTimestamp(head, time) }
        override fun play() = Unit
        override fun pause() = Unit
        override fun stop() = flush()
        override fun flush() { timestamp = null }
        override fun release() = Unit
        override fun write(buffer: ByteArray, offset: Int, size: Int) = minOf(size, accept)
        override fun setVolume(gain: Float) = Unit
        override fun getTimestamp() = timestamp
        override val playbackHeadPosition get() = timestamp?.framePosition?.toInt() ?: 0
        override val state = 1
        override val playState = 3
        override val bufferSizeInBytes = 5760
    }
}
