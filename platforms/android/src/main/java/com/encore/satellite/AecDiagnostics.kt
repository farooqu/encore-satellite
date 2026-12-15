package com.encore.satellite

import kotlin.math.log10
import kotlin.math.roundToInt

// One capture thread, one second of 10 ms blocks. Retain only totals, never PCM.
internal class AecDiagnostics {
    private var blocks = 0
    private var input = 0.0
    private var reference = 0.0
    private var output = 0.0
    private var primary = 0.0
    private var inputZero = 0
    private var outputZero = 0
    private var primaryZero = 0
    private var fallback = 0
    private var captureFault = 0
    private var voiceFault = 0
    private var musicFault = 0
    private var silenced = 0
    private var resets = 0

    fun beforeAec(mic: ByteArray, render: ByteArray, clockFallback: Boolean, captureChanged: Boolean,
                  voiceInvalid: Boolean, musicInvalid: Boolean) {
        val energy = energy(mic)
        input += energy
        if (energy == 0.0) inputZero++
        reference += energy(render)
        if (clockFallback) fallback++
        if (captureChanged) captureFault++
        if (voiceInvalid) voiceFault++
        if (musicInvalid) musicFault++
        if (captureChanged || voiceInvalid || musicInvalid) silenced++
    }

    fun onReset() { resets++ }

    fun afterAec(wakeEnergy: Double, speech: ByteArray): String? {
        output += wakeEnergy
        if (wakeEnergy == 0.0) outputZero++
        val speechEnergy = energy(speech)
        primary += speechEnergy
        if (speechEnergy == 0.0) primaryZero++
        if (++blocks < 100) return null
        val summary = "AEC3 blocks=$blocks inDbfs=${dbfs(input)} refDbfs=${dbfs(reference)} outDbfs=${dbfs(output)} " +
            "primaryDbfs=${dbfs(primary)} primaryZero=$primaryZero " +
            "inZero=$inputZero outZero=$outputZero fallback=$fallback captureFault=$captureFault " +
            "voiceFault=$voiceFault musicFault=$musicFault silenced=$silenced resets=$resets"
        blocks = 0
        input = 0.0
        reference = 0.0
        output = 0.0
        primary = 0.0
        inputZero = 0
        outputZero = 0
        primaryZero = 0
        fallback = 0
        captureFault = 0
        voiceFault = 0
        musicFault = 0
        silenced = 0
        resets = 0
        return summary
    }

    private fun energy(pcm: ByteArray): Double {
        var sum = 0.0
        for (i in pcm.indices step 2) {
            val sample = pcm16(pcm, i).toDouble()
            sum += sample * sample
        }
        return sum
    }

    private fun dbfs(sum: Double) = if (sum == 0.0) "-inf" else
        (10 * log10(sum / (blocks * (AEC_BLOCK_BYTES / 2) * 32768.0 * 32768.0))).roundToInt().toString()
}
