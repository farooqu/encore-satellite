package com.encore.satellite

import org.junit.Assert.*
import org.junit.Test

class VoiceReferenceTest {
    private val reference = VoiceReference()
    private val block = ByteArray(AEC_BLOCK_BYTES)
    private val origin = 2_000_000_000L
    private fun at(frame: Int) = origin + VOICE_FRAME_NS * frame
    private fun pcm(vararg samples: Int) = ByteArray(samples.size * 2) {
        (samples[it / 2] shr (it % 2 * 8)).toByte()
    }

    @Test fun onlyAcceptedAndPresentedSamplesSurviveCancellation() {
        // Simulate a partial write at a nonzero offset. The head later advances
        // two frames, leaving one enqueued sample and another never accepted.
        reference.accepted(pcm(12345, -1313, 625, 1138, 5555), offset = 2, count = 6)
        reference.observe(0, at(-40), 7, 0, null)
        assertFalse(reference.render(at(-2), block))
        reference.observe(2, at(55), 7, 0, 2L to at(2))
        reference.flush(at(56))
        assertTrue(reference.render(at(-1), block))
        assertArrayEquals(pcm(0, -1313, 625, 0, 0), block.copyOf(10))

        // A replacement starts at frame zero, on a separate presentation clock.
        reference.accepted(pcm(-812, 47), offset = 0, count = 4)
        reference.observe(2, at(82), 7, 0, null)
        assertTrue(reference.render(at(79), block))
        assertArrayEquals(pcm(0, -812, 47, 0), block.copyOf(8))
    }

    @Test fun widebandRenderUsesTheTrackClockAndKeepsOnlyPresentedPcmAcrossRateChange() {
        reference.startTrack(48000)
        // Leave 80 ms between two observations so a 16 kHz interpretation of
        // the native frame delta would look like a clock discontinuity.
        val lead = ByteArray(3840 * 2)
        reference.accepted(lead, 0, lead.size)
        reference.observe(3, at(-1279), 7, 0, null)
        // Two partial writes split a decimation window. Only five of the
        // six accepted frames have been presented when playback is stopped.
        val reply = pcm(900, -300, 600, -2100, 600, 12000)
        reference.accepted(reply, 0, 4)
        reference.accepted(reply, 4, 8)
        reference.observe(3845, at(60), 7, 0, 3846L to at(2))
        assertTrue(reference.render(at(0), block))
        assertArrayEquals(pcm(400, -500, 0), block.copyOf(6))
        reference.flush(at(61))

        reference.startTrack(16000)
        reference.accepted(pcm(257, -1500), 0, 4)
        reference.observe(2, at(82), 7, 0, 2L to at(82))
        assertTrue(reference.render(at(0), block))
        assertArrayEquals(pcm(400, -500, 0), block.copyOf(6))
        assertArrayEquals(pcm(0, 257, -1500, 0), block.copyOfRange(158, 166))
    }

    @Test fun routeAndUnderrunChangesDoNotReuseAnOldClock() {
        val pcm = pcm(*(IntArray(640) { 1000 + it }))
        reference.accepted(pcm, 0, pcm.size)
        reference.observe(160, at(160), 7, 0, null)
        assertTrue(reference.render(at(0), block))
        assertArrayEquals(pcm.copyOfRange(0, 320), block)
        assertFalse(reference.render(at(330), block)) // Head stalled with queued data.

        reference.observe(210, at(220), 11, 0, 209L to at(219))
        assertEquals(1L, reference.generation)
        assertFalse(reference.render(at(200), block))
        reference.observe(230, at(250), 11, 1, null)
        assertEquals(2L, reference.generation)
        assertFalse(reference.render(at(220), block))

        reference.observe(640, at(2600), 11, 1, null)
        assertTrue(reference.render(at(2440), block))
        assertArrayEquals(pcm.copyOfRange(960, 1280), block)
        reference.observe(640, at(2601), 11, 2, null) // Natural drain, no stale queued data.
        assertTrue(reference.render(at(2440), block))
        assertArrayEquals(pcm.copyOfRange(960, 1280), block)
    }

    @Test fun twentyFourKhzUsesTheNativeClockAndWeightsSplitFrames() {
        reference.startTrack(24000)
        val lead = ByteArray(2880 * 2) // 120 ms at 24 kHz, not 16 or 48 kHz.
        reference.accepted(lead, 0, lead.size)
        reference.observe(3, at(-1918), 7, 0, 3L to at(-1918))
        val reply = pcm(900, -300, 600, -2100, 600, 12000)
        reference.accepted(reply, 0, 2) // Split the first AEC window across writes.
        reference.accepted(reply, 2, 10)
        reference.observe(2885, at(4), 7, 0, 2886L to at(4))
        assertEquals(0L, reference.generation)
        assertTrue(reference.render(at(0), block))
        assertArrayEquals(pcm(500, 300, -1200, 200, 0), block.copyOf(10))
        reference.flush(at(5))

        reference.startTrack(48000)
        reference.accepted(pcm(300, 600, -300), 0, 6)
        reference.observe(3, at(7), 7, 0, 3L to at(7))
        assertTrue(reference.render(at(0), block))
        assertArrayEquals(pcm(500, 300, -1200, 200, 0, 0, 200, 0), block.copyOf(16))
    }

    @Test fun speakerTimestampCanTakeOverFromAnEarlierMixerHead() {
        reference.startTrack(48000)
        // A distinct sample per millisecond catches use of the mixer position
        // instead of what the speaker presented 148 ms behind it.
        val audio = pcm(*IntArray(48 * 800) { 1000 + it / 48 })
        reference.accepted(audio, 0, audio.size)
        for (ms in 40..640 step 40) {
            val now = at(ms * 16)
            val presented = ms - 148
            val timestamp = if (presented > 0) presented * 48L to now else null
            reference.observe(ms * 48L, now, 7, 0, timestamp)
            if (timestamp == null) continue
            for (offset in -10..20 step 10) {
                assertTrue("at $ms + $offset ms", reference.render(at((ms + offset) * 16), block))
                assertEquals(1000 + presented + offset, pcm16(block, 0))
                assertEquals(1000 + presented + offset + 9, pcm16(block, 318))
            }
        }
        assertEquals(1L, reference.generation) // Re-align AEC once, not every mixer period.

        // A real jump on the established speaker clock must still invalidate it.
        reference.observe(680 * 48L, at(680 * 16), 7, 0, 600 * 48L to at(680 * 16))
        assertFalse(reference.render(at(670 * 16), block))
        assertEquals(2L, reference.generation)
    }

    @Test fun aRegressedHeadCannotBorrowTheOldTrackClock() {
        val pcm = pcm(*(IntArray(320) { 100 + it }))
        reference.accepted(pcm, 0, pcm.size)
        reference.observe(160, at(160), 7, 0, null)
        reference.observe(10, at(200), 7, 0, null)
        reference.observe(320, at(320), 7, 0, 320L to at(320))
        assertFalse(reference.render(at(2500), block))

        reference.flush(at(2660))
        reference.accepted(pcm, 0, 320)
        reference.observe(160, at(4760), 11, 0, null)
        assertTrue(reference.render(at(4600), block))
        assertArrayEquals(pcm.copyOfRange(0, 320), block)
    }
}
