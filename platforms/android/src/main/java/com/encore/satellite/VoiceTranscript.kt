package com.encore.satellite

import android.os.Build
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.compositeOver
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

internal data class VoiceTranscript(
    val generation: Long, val current: Turn, val earlier: List<Turn> = emptyList(), val finished: Boolean = false,
    val notRecognized: Boolean = false,
) {
    data class Turn(val number: Long, val heard: String, val reply: String) {
        val hasText get() = heard.isNotBlank() || reply.isNotBlank()
    }
}

internal fun VoiceTranscript?.update(state: EncoreState, local: Boolean, active: Boolean): VoiceTranscript? {
    if (!state.running || !state.voiceKnown || !state.connected || state.inhibited || state.muted) return null
    val prior = this?.takeIf { it.generation == state.generation }
    val sameTurn = prior?.current?.number == state.turn
    val declined = state.reason == "answered_elsewhere" || state.reason == "wake_rejected"
    val unelected = local && state.invocation == "wake" && !state.accepted && !sameTurn
    // A speculative wake must not erase a completed transcript unless it wins.
    if (declined || unelected) return prior?.takeIf { it.finished && !sameTurn && (!active || local) }
    val turn = VoiceTranscript.Turn(state.turn, state.heard, state.reply)
    if (!active) {
        // The engine retains the final text after drain. Never treat an idle snapshot
        // as a new conversation, or keep a cancelled or interrupted turn on screen.
        return prior?.takeIf { sameTurn && state.phase == "idle" &&
            (state.reason == "done" || state.reason == "not_recognized") &&
            (turn.hasText || it.earlier.isNotEmpty()) }?.copy(current = turn, finished = true,
            notRecognized = state.reason == "not_recognized")
    }
    if (!local) return null
    if (sameTurn && prior != null) return prior.copy(current = turn, finished = false, notRecognized = false)
    val earlier = if (state.invocation == "follow_up" && prior != null && !prior.finished)
        if (prior.current.hasText) prior.earlier + prior.current else prior.earlier else emptyList()
    return VoiceTranscript(state.generation, turn, earlier)
}

@Composable private fun voiceColors(): ColorScheme {
    val dark = isSystemInDarkTheme()
    val context = LocalContext.current
    return remember(context, LocalConfiguration.current, dark) {
        if (Build.VERSION.SDK_INT >= 31) {
            if (dark) dynamicDarkColorScheme(context) else dynamicLightColorScheme(context)
        } else if (dark) darkColorScheme() else lightColorScheme()
    }
}

@Composable internal fun VoiceWakeCue(modifier: Modifier) {
    val colors = voiceColors()
    val shape = RoundedCornerShape(12.dp)
    Row(modifier.size(38.dp, 20.dp).shadow(2.dp, shape).background(colors.surface, shape).testTag("voice-wake-cue"),
        horizontalArrangement = Arrangement.spacedBy(2.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically) {
        for (height in listOf(3, 7, 3)) {
            Box(Modifier.size(3.dp, height.dp).background(colors.primary, RoundedCornerShape(2.dp)))
        }
    }
}

@Composable internal fun ConversationOverlay(call: VoiceTranscript, state: EncoreState, timers: List<TimerCountdown>,
    pendingWake: Boolean, reducedMotion: Boolean, onClose: () -> Unit, onDismiss: () -> Unit) {
    val notRecognized = if (call.finished) call.notRecognized else state.reason == "not_recognized"
    val phase = when {
        notRecognized -> ConversationPhase.Error
        call.finished -> ConversationPhase.Done
        state.phase == "error" || state.outputState == "failed" -> ConversationPhase.Error
        state.phase == "speaking" || state.outputState in setOf("queued", "playing", "draining") -> ConversationPhase.Replying
        state.phase == "working" -> ConversationPhase.Working
        else -> ConversationPhase.Listening
    }
    val colors = MaterialTheme.colorScheme
    val scroll = key(call.generation, call.earlier.firstOrNull()?.number ?: call.current.number) { rememberScrollState() }
    val threshold = with(LocalDensity.current) { 8.dp.roundToPx() }
    val atBottom = scroll.maxValue == Int.MAX_VALUE || scroll.maxValue - scroll.value <= threshold
    LaunchedEffect(call.earlier, call.current) {
        if (call.current.hasText && atBottom) {
            withFrameNanos { }
            scroll.scrollTo(scroll.maxValue)
        }
    }
    val shape = if (LocalConfiguration.current.isScreenRound) MaterialTheme.shapes.extraLarge else RectangleShape
    Surface(Modifier.fillMaxSize().testTag("voice-transcript").semantics { paneTitle = "Voice conversation" },
        color = colors.background, shape = shape) {
        BoxWithConstraints(Modifier.fillMaxSize().background(Brush.verticalGradient(listOf(colors.background,
            phase.color.copy(alpha = .07f).compositeOver(colors.background)))).safeDrawingPadding()) {
            val compact = maxWidth < 520.dp || maxHeight < 420.dp
            Column(Modifier.fillMaxSize().padding(horizontal = if (compact) 20.dp else 44.dp,
                vertical = if (compact) 12.dp else 28.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(painterResource(R.drawable.ic_second_pulse), contentDescription = "Encore Satellite",
                        modifier = Modifier.size(44.dp), tint = colors.onSurface)
                    if (pendingWake) VoiceWakeCue(Modifier)
                    Spacer(Modifier.weight(1f))
                    // Input can stay open during recognition and playback. Don't hide that fact behind the reply state.
                    if (state.microphoneVisible && !pendingWake && phase != ConversationPhase.Listening) {
                        Text("Mic on", color = ConversationPhase.Listening.color, style = MaterialTheme.typography.labelLarge)
                    }
                    if (timers.isNotEmpty()) Surface(color = colors.surface, shape = RoundedCornerShape(24.dp)) {
                        Text(timers.first().label + if (timers.size > 1) " · +${timers.size - 1}" else "",
                            Modifier.padding(horizontal = 12.dp, vertical = 6.dp), color = colors.onSurface,
                            style = MaterialTheme.typography.labelLarge)
                    }
                }
                if (state.problem.isNotEmpty()) SatelliteNotice(state.problem, onDismiss, Modifier.fillMaxWidth())
                Column(Modifier.weight(1f).widthIn(max = 1000.dp).fillMaxWidth().verticalScroll(scroll)
                    .semantics { liveRegion = LiveRegionMode.Polite }, verticalArrangement = Arrangement.Center) {
                    call.earlier.forEach { turn ->
                        if (turn.heard.isNotBlank()) TranscriptText(turn.heard, "You", 16, colors.onSurfaceVariant)
                        if (turn.reply.isNotBlank()) TranscriptText(turn.reply, "Encore", 20, colors.onSurface,
                            Modifier.padding(bottom = 14.dp))
                    }
                    Text(if (phase == ConversationPhase.Listening && !state.microphoneVisible) "Opening microphone" else phase.label,
                        color = phase.color, style = MaterialTheme.typography.titleMedium)
                    if (call.current.heard.isNotBlank()) TranscriptText(call.current.heard, "You", if (compact) 17 else 23,
                        colors.onSurfaceVariant, Modifier.padding(top = 8.dp))
                    if (call.current.reply.isNotBlank()) TranscriptText(call.current.reply, "Encore", if (compact) 36 else 56,
                        colors.onSurface, Modifier.padding(top = 6.dp))
                    if (call.current.reply.isBlank() || phase == ConversationPhase.Error) {
                        val prompt = when (phase) {
                            ConversationPhase.Listening -> if (state.microphoneVisible) "Go ahead." else "One moment."
                            ConversationPhase.Working -> "One moment."
                            ConversationPhase.Replying -> null
                            ConversationPhase.Done -> null
                            ConversationPhase.Error -> if (notRecognized) "I didn’t catch that."
                                else if (state.outputState == "failed") "Playback unavailable." else "Couldn't complete the request."
                        }
                        if (prompt != null) Text(prompt, Modifier.padding(top = 6.dp), color = colors.onSurface,
                            style = MaterialTheme.typography.displayMedium.copy(fontSize = (if (compact) 36 else 56).sp,
                                lineHeight = (if (compact) 40 else 62).sp))
                    }
                }
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp)) {
                    Box(Modifier.weight(1f)) {
                        key(call.generation, call.current.number, phase) {
                            ConversationSignal(phase, state, reducedMotion, Modifier.widthIn(max = 440.dp).fillMaxWidth().height(40.dp))
                        }
                    }
                    FilledTonalButton(onClick = onClose, modifier = Modifier.heightIn(min = 48.dp)
                        .testTag(if (call.finished) "close-voice-transcript" else "stop").semantics {
                            contentDescription = if (call.finished) "Close voice panel" else "Stop voice turn"
                            if (!call.finished) stateDescription = state.status
                        }) {
                        if (!call.finished) Box(Modifier.size(9.dp).background(LocalContentColor.current, RoundedCornerShape(2.dp)))
                        Text(if (call.finished) "Close" else "Stop", Modifier.padding(start = if (call.finished) 0.dp else 8.dp))
                    }
                }
            }
        }
    }
}

@Composable private fun TranscriptText(text: String, speaker: String, size: Int, color: Color, modifier: Modifier = Modifier) {
    Text(text, modifier.semantics { contentDescription = "$speaker: $text" }, color = color, fontSize = size.sp,
        lineHeight = (size * 1.14f).sp, fontWeight = if (size >= 36) FontWeight.Medium else FontWeight.Normal)
}

@Composable internal fun TimerSheet(state: EncoreState, timers: List<TimerCountdown>,
    ringing: Boolean, pendingWake: Boolean, modifier: Modifier, onClose: () -> Unit, onStopAlert: () -> Unit) {
    val ringingNames = state.ring?.names.orEmpty().takeIf { ringing }.orEmpty()
    val shape = if (LocalConfiguration.current.isScreenRound) RoundedCornerShape(26.dp)
        else RoundedCornerShape(topStart = 26.dp, topEnd = 26.dp)
    MaterialTheme(colorScheme = voiceColors()) {
        val colors = MaterialTheme.colorScheme
        Surface(modifier.testTag("timer-sheet"), color = colors.surface, shape = shape, shadowElevation = 8.dp) {
            Column(Modifier.navigationBarsPadding().padding(start = 18.dp, top = 3.dp, end = 18.dp, bottom = 8.dp)) {
                if (!ringing) Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text("Timers", style = MaterialTheme.typography.titleLarge, modifier = Modifier.semantics { heading() })
                    Spacer(Modifier.weight(1f))
                    if (pendingWake) VoiceWakeCue(Modifier.padding(end = 8.dp))
                    IconButton(onClick = onClose, modifier = Modifier.size(48.dp).semantics { contentDescription = "Close timers" }) {
                        Text("×", fontSize = 23.sp, color = colors.onSurfaceVariant)
                    }
                }
                if (ringing) {
                    val count = state.ring?.count ?: 0
                    val title = if (count > 1) "$count alerts ringing" else "Alert ringing"
                    val name = if (ringingNames.isEmpty()) state.ring?.name.orEmpty().ifBlank { title } else title
                    Row(Modifier.fillMaxWidth().padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        Column(Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Assertive }) {
                            Text(name, style = MaterialTheme.typography.titleLarge, maxLines = 2, overflow = TextOverflow.Ellipsis)
                            if (name != title) Text(title, color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodySmall)
                        }
                        Button(onClick = onStopAlert, modifier = Modifier.heightIn(min = 48.dp).testTag("stop-alert")
                            .semantics { stateDescription = title },
                            colors = ButtonDefaults.buttonColors(containerColor = Color(0xffffc88b), contentColor = Color(0xff321c0b))) {
                            Text("Stop alert")
                        }
                    }
                }
                Column(Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState())) {
                    if (ringingNames.isNotEmpty()) {
                        Text(ringingNames.joinToString(", ") { it.ifBlank { "Timer" } }, Modifier.padding(bottom = 8.dp),
                            style = MaterialTheme.typography.bodyLarge)
                    }
                    if (timers.isNotEmpty()) {
                        Text(if (timers.size == 1) "1 running timer" else "${timers.size} running timers",
                            Modifier.padding(top = 4.dp, bottom = 4.dp).semantics { heading() },
                            style = MaterialTheme.typography.labelLarge, color = colors.onSurfaceVariant)
                        timers.forEach { timer ->
                            HorizontalDivider(color = colors.outlineVariant)
                            Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                                Text(timer.name.ifBlank { "Timer" }, Modifier.weight(1f).padding(end = 12.dp), color = colors.onSurfaceVariant)
                                Text(timer.label, style = MaterialTheme.typography.titleMedium)
                            }
                        }
                    }
                }
            }
        }
    }
}
