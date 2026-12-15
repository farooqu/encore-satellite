package com.encore.satellite

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.AudioTimestamp
import android.media.AudioTrack
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AudioEffect
import android.os.Build
import android.os.SystemClock
import android.util.Log
import com.encore.engine.mobile.Audio
import kotlin.math.sqrt

/** One microphone feeds both the local model executor and the voice transport. */
class AudioIo internal constructor(private val context: Context, voiceAec: Boolean,
                                   private val preferPlatformAec: Boolean = false,
                                   private val mixOutputReference: ((Long, ByteArray) -> Pair<Boolean, Long>)? = null) : Audio {
    constructor(context: Context) : this(context, voiceAec = true)

    private val reference = if (voiceAec) VoiceReference() else null
    private val renderTimestamp = AudioTimestamp()
    @Volatile private var recording = false
    data class MicrophoneFrame(val at: Long = 0, val level: Float = 0f, val waveform: List<Float> = emptyList())
    @Volatile private var microphone = MicrophoneFrame()
    private val visualLock = Any()
    private var visualTurn: Pair<Long, Long>? = null
    private var visualEpoch = 0L
    val captureProblem: String get() = runCatching {
        when {
            context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED -> "Microphone permission required"
            checkNotNull(context.getSystemService(AudioManager::class.java)).isMicrophoneMute -> "Microphone blocked by Android"
            !recording || microphone.at == 0L || SystemClock.elapsedRealtimeNanos() - microphone.at !in 0..250_000_000L -> "Microphone unavailable"
            Build.VERSION.SDK_INT >= 29 -> when (recorder?.activeRecordingConfiguration?.isClientSilenced) {
                true -> "Microphone silenced by Android"
                false -> ""
                null -> "Microphone status unavailable"
            }
            else -> ""
        }
    }.getOrDefault("Microphone status unavailable")
    val captureReady: Boolean get() = captureProblem.isEmpty()

    // A new input turn cannot inherit a block whose read started before entry.
    // Clearing visualization never stops capture needed for wake/stop models.
    fun microphoneFrame(generation: Long, turn: Long, visible: Boolean): MicrophoneFrame {
        val ready = captureReady // Platform queries never hold the capture publication lock.
        return synchronized(visualLock) {
            val next = if (visible) generation to turn else null
            if (next != visualTurn) {
                visualTurn = next
                visualEpoch++
                microphone = microphone.copy(level = 0f, waveform = emptyList())
            }
            if (ready) microphone else MicrophoneFrame()
        }
    }

    fun clearVisualization() = synchronized(visualLock) {
        visualTurn = null
        visualEpoch++
        microphone = microphone.copy(level = 0f, waveform = emptyList())
    }
    @Volatile private var recorder: AudioRecord? = null
    private var platformEffect: AcousticEchoCanceler? = null
    private var captureThread: Thread? = null
    private val outputLock = Any()
    private var track: AudioTrack? = null
    private var epoch = 0L
    private var written = 0L
    private data class PlaybackSpan(val end: Long, val level: Float)
    private val playback = ArrayDeque<PlaybackSpan>()

    // Source PCM at the host playback head, not queued-write arrival or acoustic loudness.
    fun playbackLevel(): Float? = synchronized(outputLock) {
        val output = track ?: return@synchronized null
        if (output.playState != AudioTrack.PLAYSTATE_PLAYING) return@synchronized null
        val head = output.playbackHeadPosition.toLong() and 0xffffffffL
        while (playback.isNotEmpty() && playback.first().end <= head) playback.removeFirst()
        playback.firstOrNull()?.level
    }

    @SuppressLint("MissingPermission") // startCapture checks the permission before opening either source.
    private fun openCapture(source: Int): Pair<AudioRecord, AcousticEchoCanceler?> {
        val input = AudioRecord.Builder()
            .setAudioSource(source)
            .setAudioFormat(format(AudioFormat.CHANNEL_IN_MONO))
            .setBufferSizeInBytes(maxOf(6400, AudioRecord.getMinBufferSize(16000,
                AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)))
            .build()
        var effect: AcousticEchoCanceler? = null
        try {
            check(input.state == AudioRecord.STATE_INITIALIZED)
            if (source == MediaRecorder.AudioSource.VOICE_COMMUNICATION) {
                effect = checkNotNull(AcousticEchoCanceler.create(input.audioSessionId))
                check(effect.enabled || effect.setEnabled(true) == AudioEffect.SUCCESS)
            }
            input.startRecording()
            check(input.recordingState == AudioRecord.RECORDSTATE_RECORDING)
            check(effect == null || effect.enabled)
            return input to effect
        } catch (error: Exception) {
            effect?.release()
            input.release()
            throw error
        }
    }

    internal val usingAndroidAec: Boolean get() = platformEffect != null

    fun startCapture(consume: (primary: ByteArray, aec: ByteArray) -> Unit, failure: () -> Unit, forceAec3: Boolean = false) {
        if (recording) return
        check(context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED)
        val platform = if (preferPlatformAec && !forceAec3) try {
            if (AcousticEchoCanceler.isAvailable()) openCapture(MediaRecorder.AudioSource.VOICE_COMMUNICATION) else null
        } catch (error: RuntimeException) {
            Log.w("EncoreAudio", "Android session AEC unavailable; using Encore AEC3", error)
            null
        } else null
        val (input, effect) = platform ?: try {
            openCapture(MediaRecorder.AudioSource.UNPROCESSED)
        } catch (error: RuntimeException) {
            Log.w("EncoreAudio", "Unprocessed input unavailable; using voice recognition with AEC3", error)
            openCapture(MediaRecorder.AudioSource.VOICE_RECOGNITION)
        }
        platformEffect = effect
        recorder = input
        recording = true
        captureThread = Thread({
            android.os.Process.setThreadPriority(android.os.Process.THREAD_PRIORITY_AUDIO)
            var aec: VoiceAec? = null
            try {
                if (effect == null && reference != null) aec = VoiceAec()
                val diagnostics = if (BuildConfig.DEV_AEC_SETTINGS && aec != null) AecDiagnostics() else null
                val block = ByteArray(if (aec != null) AEC_BLOCK_BYTES else 640)
                val primary = if (aec != null) ByteArray(AEC_BLOCK_BYTES) else block
                val render = ByteArray(AEC_BLOCK_BYTES)
                val captureTimestamp = AudioTimestamp()
                var framesRead = 0L
                var lastRead = 0L
                var lastStart = 0L
                var inputRoute: Int? = null
                var generation = -1L
                var reset = false
                while (recording && recorder === input) {
                    val observedEpoch = synchronized(visualLock) { visualEpoch }
                    var count = 0
                    do {
                        val n = input.read(block, count, block.size - count, AudioRecord.READ_BLOCKING)
                        if (!recording || recorder !== input) break
                        check(n > 0 && n % 2 == 0)
                        count += n
                    } while (aec != null && count < block.size)
                    val observedAt = SystemClock.elapsedRealtimeNanos()
                    if (!recording || recorder !== input) break
                    if (aec != null && reference != null) {
                        val now = System.nanoTime()
                        val frameCount = count / 2
                        val route = input.routedDevice?.id
                        if (diagnostics != null && (lastRead == 0L || route != inputRoute)) {
                            val supported = context.getSystemService(AudioManager::class.java)
                                ?.getProperty(AudioManager.PROPERTY_SUPPORT_AUDIO_SOURCE_UNPROCESSED)
                            val mapping = if (Build.VERSION.SDK_INT >= 28) runCatching {
                                input.activeMicrophones.flatMap { mic -> mic.channelMapping.map { it.second } }
                            }.getOrNull() else null
                            Log.i("EncoreAudio", "AEC3 source=${input.audioSource} unprocessedSupported=$supported " +
                                "channelMapping=$mapping primary=NS+AGC2 wake=AEC3")
                        }
                        // Map the first frame using the recorder's frame clock.
                        // Without a plausible timestamp, anchor reads to their
                        // completion without adding scheduler jitter every block.
                        val readAnchor = now - frameCount * VOICE_FRAME_NS
                        val expected = lastStart + frameCount * VOICE_FRAME_NS
                        val measured = if (input.getTimestamp(captureTimestamp, AudioTimestamp.TIMEBASE_MONOTONIC) == AudioRecord.SUCCESS)
                            captureTimestamp.nanoTime + (framesRead - captureTimestamp.framePosition) * VOICE_FRAME_NS
                        else Long.MIN_VALUE
                        val plausible = measured in (readAnchor - 150_000_000L)..readAnchor
                        val start = when {
                            plausible -> measured
                            lastRead != 0L && expected in (readAnchor - 20_000_000L)..readAnchor -> expected
                            else -> readAnchor
                        }
                        val captureChanged = lastRead != 0L && (route != inputRoute ||
                            now - lastRead > 80_000_000L || kotlin.math.abs(start - expected) > 20_000_000L)
                        inputRoute = route
                        framesRead += frameCount
                        lastStart = start
                        lastRead = now
                        val (usable, currentGeneration) = synchronized(outputLock) {
                            track?.let { observeReference(it) }
                            reference.render(start, render) to reference.generation
                        }
                        val extraReference = mixOutputReference?.invoke(start, render)
                        val renderGeneration = currentGeneration + (extraReference?.second ?: 0L)
                        val musicInvalid = extraReference?.first == false
                        diagnostics?.beforeAec(block, render, !plausible, captureChanged, !usable, musicInvalid)
                        if (!usable || musicInvalid || captureChanged) {
                            block.fill(0)
                            primary.fill(0)
                            reset = true
                        } else {
                            if (reset || generation != renderGeneration) {
                                aec.reset()
                                diagnostics?.onReset()
                            }
                            reset = false
                            aec.process(render, block, primary)
                        }
                        generation = renderGeneration
                    }
                    var energy = 0.0
                    for (i in 0 until count step 2) {
                        val sample = ((block[i].toInt() and 255) or (block[i + 1].toInt() shl 8)).toShort().toDouble()
                        energy += sample * sample
                    }
                    diagnostics?.afterAec(energy, primary)?.let { Log.i("EncoreAudio", it) }
                    val level = (sqrt(energy / (count / 2)) / 7000).toFloat().coerceIn(0f, 1f)
                    val waveform = List(64) { point ->
                        val at = (point * (count / 2) / 64) * 2
                        (((block[at].toInt() and 255) or (block[at + 1].toInt() shl 8)).toShort() / 10000f).coerceIn(-1f, 1f)
                    }
                    if (recording && recorder === input) {
                        val wake = block.copyOf(count)
                        consume(if (primary === block) wake else primary.copyOf(count), wake)
                    }
                    synchronized(visualLock) {
                        if (recording && recorder === input) microphone = if (observedEpoch == visualEpoch && visualTurn != null)
                            MicrophoneFrame(observedAt, level, waveform)
                        else MicrophoneFrame(observedAt)
                    }
                }
            } catch (_: Exception) {
                if (recording && recorder === input) failure()
            } catch (_: LinkageError) {
                // A missing or unusable native engine is a capture failure, not
                // permission to feed raw audio through the voice path.
                if (recording && recorder === input) failure()
            } finally {
                aec?.close()
                synchronized(visualLock) {
                    if (recorder === input) { microphone = MicrophoneFrame(); visualEpoch++; visualTurn = null }
                }
            }
        }, "encore-microphone").also { it.start() }
    }

    fun stopCapture() {
        recording = false
        synchronized(visualLock) { microphone = MicrophoneFrame(); visualEpoch++; visualTurn = null }
        recorder?.let { runCatching { it.stop() } }
        captureThread?.join(1000)
        captureThread = null
        platformEffect?.release()
        platformEffect = null
        recorder?.release()
        recorder = null
    }

    override fun supportsVoiceRate(rate: Int): Boolean = openTrack(rate)?.let {
        it.release()
        true
    } ?: false

    private fun openTrack(rate: Int): AudioTrack? {
        val minimum = AudioTrack.getMinBufferSize(rate, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_16BIT)
        if (minimum <= 0) return null
        return try {
            AudioTrack.Builder()
                .setAudioAttributes(AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ASSISTANT)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH).build())
                .setAudioFormat(format(AudioFormat.CHANNEL_OUT_MONO, rate))
                .setBufferSizeInBytes(maxOf(rate * 2 / 5, minimum)) // At least 200 ms.
                .setTransferMode(AudioTrack.MODE_STREAM).build().let {
                    if (it.state == AudioTrack.STATE_INITIALIZED && it.sampleRate == rate) it
                    else { it.release(); null }
                }
        } catch (error: RuntimeException) {
            Log.w("EncoreAudio", "Could not open $rate Hz voice playback", error)
            null
        }
    }

    override fun writeVoice(pcm: ByteArray, rate: Int, epoch: Long): Boolean {
        var offset = 0
        while (offset < pcm.size) {
            val count = synchronized(outputLock) {
                if (epoch != this.epoch) return false
                // Drain/Flush ends the previous stream; don't play a new stream at its rate.
                if (track?.sampleRate != rate) releaseTrack()
                val output = track ?: (openTrack(rate) ?: return false).also {
                    try { it.play() } catch (error: IllegalStateException) {
                        it.release()
                        Log.w("EncoreAudio", "Could not start $rate Hz voice playback", error)
                        return false
                    }
                    track = it
                    reference?.startTrack(rate)
                }
                if (reference != null) observeReference(output)
                output.write(pcm, offset, pcm.size - offset, AudioTrack.WRITE_NON_BLOCKING).also {
                    if (it > 0) {
                        reference?.accepted(pcm, offset, it)
                        val head = output.playbackHeadPosition.toLong() and 0xffffffffL
                        while (playback.isNotEmpty() && playback.first().end <= head) playback.removeFirst()
                        // Retain only accepted PCM, in at most 20 ms envelope bins.
                        var start = offset
                        val end = offset + it
                        while (start < end) {
                            val next = minOf(start + rate * 2 / 50, end)
                            var energy = 0.0
                            for (i in start until next - 1 step 2) {
                                val sample = ((pcm[i].toInt() and 255) or (pcm[i + 1].toInt() shl 8)).toShort().toDouble()
                                energy += sample * sample
                            }
                            val level = (sqrt(energy / ((next - start) / 2)) / 10000).toFloat().coerceIn(0f, 1f)
                            playback.addLast(PlaybackSpan(written + (next - offset) / 2, level))
                            start = next
                        }
                        written += it / 2
                    } else if (it < 0) {
                        // A dead track cannot supply clocks or consume the queue.
                        releaseTrack()
                    }
                }
            }
            if (count < 0) return false
            offset += count
            if (count == 0) Thread.sleep(5)
        }
        return true
    }

    override fun drainVoice(epoch: Long): Boolean {
        // AudioTrack.write only queues audio. Wait for the playback head instead.
        val deadline = System.nanoTime() + 30_000_000_000L
        while (System.nanoTime() < deadline) {
            synchronized(outputLock) {
                if (epoch != this.epoch) return false
                val output = track ?: return true
                if ((output.playbackHeadPosition.toLong() and 0xffffffffL) >= written) return true
            }
            Thread.sleep(5)
        }
        return false
    }

    override fun flushVoice(epoch: Long) = synchronized(outputLock) {
        this.epoch = epoch
        releaseTrack()
    }

    private fun observeReference(output: AudioTrack, route: Int? = output.routedDevice?.id) {
        val tap = reference ?: return
        val timestamp = if (output.getTimestamp(renderTimestamp)) renderTimestamp.framePosition to renderTimestamp.nanoTime else null
        val head = output.playbackHeadPosition.toLong() and 0xffffffffL
        tap.observe(head, System.nanoTime(), route, output.underrunCount, timestamp)
    }

    private fun releaseTrack() {
        track?.let {
            val route = if (reference != null) it.routedDevice?.id else null
            it.pause()
            if (reference != null) {
                // Pause freezes the head. Flush resets it and discards the queued tail.
                observeReference(it, route)
                reference.flush(System.nanoTime())
            }
            it.flush()
            it.release()
        }
        track = null
        written = 0
        playback.clear()
    }

    fun release() {
        stopCapture()
        synchronized(outputLock) { epoch++; releaseTrack() }
    }

    private fun format(channel: Int, rate: Int = 16000) = AudioFormat.Builder().setSampleRate(rate)
        .setEncoding(AudioFormat.ENCODING_PCM_16BIT).setChannelMask(channel).build()
}
