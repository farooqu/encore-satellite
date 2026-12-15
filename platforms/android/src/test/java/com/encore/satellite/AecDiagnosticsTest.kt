package com.encore.satellite

import org.junit.Assert.*
import org.junit.Test

class AecDiagnosticsTest {
    @Test fun reportsLevelsAndOverlappingFaultsOncePerSecond() {
        val stats = AecDiagnostics()
        val mic = ByteArray(320) { if (it % 2 == 0) 0 else -64 }
        val render = ByteArray(320) { if (it % 2 == 0) 0 else 32 }
        val primary = ByteArray(320) { if (it % 2 == 0) 0 else 8 }
        val silence = ByteArray(320)
        repeat(100) { i ->
            stats.beforeAec(mic, render, true, i == 0, i == 1, i < 3)
            if (i == 3) stats.onReset()
            val line = stats.afterAec(if (i < 3) 0.0 else 160 * 4096.0 * 4096.0, if (i < 4) silence else primary)
            if (i < 99) assertNull(line) else assertEquals(
                "AEC3 blocks=100 inDbfs=-6 refDbfs=-12 outDbfs=-18 primaryDbfs=-24 primaryZero=4 inZero=0 outZero=3 fallback=100 " +
                    "captureFault=1 voiceFault=1 musicFault=3 silenced=3 resets=1", line)
        }
        repeat(100) { i ->
            stats.beforeAec(silence, silence, false, false, false, false)
            val line = stats.afterAec(0.0, silence)
            if (i < 99) assertNull(line) else assertEquals(
                "AEC3 blocks=100 inDbfs=-inf refDbfs=-inf outDbfs=-inf primaryDbfs=-inf primaryZero=100 inZero=100 outZero=100 fallback=0 " +
                    "captureFault=0 voiceFault=0 musicFault=0 silenced=0 resets=0", line)
        }
    }
}
