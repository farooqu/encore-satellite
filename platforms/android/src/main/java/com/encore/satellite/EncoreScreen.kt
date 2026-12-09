package com.encore.satellite

import android.content.Context
import android.net.Uri
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.AbsoluteAlignment
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.changedToUpIgnoreConsumed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.encore.engine.mobile.Mobile
import kotlinx.coroutines.delay

private val DisplayDarkColors = darkColorScheme(
    primary = Color(0xff37c8fd), onPrimary = Color(0xff002e3e),
    primaryContainer = Color(0xff002e3e), onPrimaryContainer = Color(0xff7bd4fb),
    background = Color(0xff111111), surface = Color(0xff1c1c1c), onBackground = Color(0xffe1e1e1),
    onSurface = Color(0xffe1e1e1), onSurfaceVariant = Color(0xffababab), outlineVariant = Color(0xff363636),
    secondaryContainer = Color(0xff292929), onSecondaryContainer = Color(0xffe1e1e1),
)
private val DisplayLightColors = lightColorScheme(
    primary = Color(0xff006787), onPrimary = Color.White,
    primaryContainer = Color(0xffdff3fc), onPrimaryContainer = Color(0xff006787),
    background = Color(0xfffafafa), surface = Color.White, onBackground = Color(0xff141414),
    onSurface = Color(0xff141414), onSurfaceVariant = Color(0xff5e5e5e), outlineVariant = Color(0xffe0e0e0),
    secondaryContainer = Color(0xfff3f3f3), onSecondaryContainer = Color(0xff141414),
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun EncoreScreen(state: EncoreState, onStart: () -> Unit, onTalk: () -> Unit, onStop: () -> Unit,
    onMuted: (Boolean) -> Unit, noiseKey: () -> String,
    musicToken: () -> String, onMusicEnable: (String?) -> Unit, onMusicDisconnect: () -> Unit,
    onMusicCommand: (String) -> Unit, onDismiss: () -> Unit, onUpdate: () -> Unit = {},
    onUpdateRequest: (Boolean) -> Unit = {},
    onBluetooth: () -> Unit = {},
    reducedMotion: Boolean = systemReducedMotion(),
    onMonitorOverlay: (Long, Boolean) -> Unit = { _, _ -> },
    onPairHomeAssistant: () -> Unit = {},
    microphonePermissionGranted: Boolean = true,
    dashboardAuth: DashboardAuth? = null,
    dashboardContent: (@Composable (openDashboardSetup: () -> Unit) -> Unit)? = null,
    onMakeHome: (() -> Unit)? = null, onOpenSystemSettings: () -> Unit = {},
    onNotificationSettings: () -> Unit = {}, onSetup: () -> Unit = {},
    onStopAlert: (Long) -> Unit = { onStop() }, onMusicRevoke: () -> Unit = {},
    onForceAec3: ((Boolean) -> Unit)? = null) {
    val voiceVisible = state.interactionVisible || state.microphoneVisible
    val runningTimers = state.timers.takeIf { state.running && state.connected && state.voiceKnown }.orEmpty()
    val ringing = state.voiceKnown && state.alertVisible && state.alert
    // Only local Assist invocations use the transcript. Unclassified and remote
    // sessions keep the existing indicator, including its monitor admission hook.
    val localAssist = state.voiceKnown && state.invocation in setOf("wake", "manual", "follow_up") &&
        state.monitorId == 0L && !state.announcing && !state.alert && state.outputOwner in setOf("", "voice")
    val legacyVisible = voiceVisible && !localAssist
    var transcript by remember { mutableStateOf<VoiceTranscript?>(null) }
    val panel = transcript.update(state, localAssist, voiceVisible)
    if (transcript != panel) SideEffect { transcript = panel }
    LaunchedEffect(panel?.takeIf { it.finished }) {
        if (panel?.finished == true) { delay(6000); transcript = null }
    }
    val pendingWake = localAssist && state.microphoneVisible && state.invocation == "wake" && !state.accepted &&
        state.phase == "tentative" && state.reason.isEmpty()
    var timersExpanded by remember(state.generation, runningTimers.isNotEmpty()) { mutableStateOf(false) }
    val overlayVisible = panel != null && !legacyVisible && !ringing
    val sheetVisible = ringing || (!legacyVisible && timersExpanded)
    val foregroundVisible = overlayVisible || sheetVisible || legacyVisible
    var settingsVisible by remember(foregroundVisible) { mutableStateOf(false) }
    var dashboardSetupOpen by remember(dashboardContent != null) { mutableStateOf(false) }
    val dashboardSetupVisible = dashboardSetupOpen && !foregroundVisible && !settingsVisible
    var pickerOrigin by remember(settingsVisible, dashboardSetupOpen) { mutableStateOf<String?>(null) }
    val context = LocalContext.current
    val displayPrefs = remember(context) { context.getSharedPreferences("dashboard-display", Context.MODE_PRIVATE) }
    var selection by remember(displayPrefs) {
        mutableStateOf(displayPrefs.getString("selection", null)?.let(DashboardSelection::decode))
    }
    val displayOrigin = selection?.origin.orEmpty()
    val displayPages = selection?.pages.orEmpty()
    fun saveDisplay(origin: String, pages: List<DashboardPage>) {
        val next = DashboardSelection(origin, pages)
        displayPrefs.edit().putString("selection", next.encode()).apply()
        selection = next
    }
    fun closePicker() {
        if (dashboardAuth?.attempt?.origin == pickerOrigin) dashboardAuth?.cancel()
        pickerOrigin = null
    }
    val music = state.music
    val showMusic = music.enabled && !music.stopped && music.groupPlayback != "stopped" &&
        (music.playing || music.groupPlayback == "paused")
    fun closeSettings() { settingsVisible = false }
    fun closePanel() {
        transcript = null
        if (panel?.finished == false) onStop()
    }
    fun stopAlert() = onStopAlert(state.ring?.sequence ?: 0L)
    val round = LocalConfiguration.current.isScreenRound
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) DisplayDarkColors else DisplayLightColors) {
        BoxWithConstraints(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background).roundSafeArea()) {
            val landscape = !round && maxWidth > maxHeight
            val displayCovered = settingsVisible || dashboardSetupVisible
            val swipeEnabled = !displayCovered && !foregroundVisible && !pendingWake
            val sectionDock = !round && dashboardContent == null && !state.needsHomeAssistantSetup &&
                (state.running || microphonePermissionGranted) && !legacyVisible && !pendingWake
            var dockTap by remember(swipeEnabled) { mutableIntStateOf(0) }
            LaunchedEffect(dockTap) {
                if (dockTap != 0) {
                    delay(5_000)
                    dockTap = 0
                }
            }
            val revealDock = if (swipeEnabled && !sectionDock) Modifier.pointerInput(Unit) {
                awaitEachGesture {
                    // Observe taps without stealing them from the dashboard or the dock buttons.
                    val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                    while (true) {
                        val change = awaitPointerEvent(PointerEventPass.Initial).changes.singleOrNull() ?: break
                        if (change.id != down.id || (change.position - down.position).getDistance() > viewConfiguration.touchSlop ||
                            change.uptimeMillis - down.uptimeMillis >= viewConfiguration.longPressTimeoutMillis) break
                        if (!change.pressed) {
                            if (change.changedToUpIgnoreConsumed()) dockTap++
                            break
                        }
                    }
                }
            } else Modifier
            Box(Modifier.fillMaxSize().testTag("satellite-display").semantics {
                if (displayCovered) hideFromAccessibility()
                else if (swipeEnabled && !sectionDock && dockTap == 0) {
                    customActions = listOf(CustomAccessibilityAction("Show satellite controls") { dockTap++; true })
                }
            }.focusProperties { canFocus = !displayCovered }.then(revealDock)) {
                val showSecondary = sectionDock || legacyVisible || pendingWake || dockTap != 0
                val showControls = !displayCovered && !sheetVisible && !overlayVisible && (dashboardContent == null || showSecondary)
                val colors = MaterialTheme.colorScheme
                val buttons: @Composable () -> Unit = {
                    if (showSecondary) MuteButton(state, { if (swipeEnabled && !sectionDock) dockTap++; onMuted(it) })
                    val startMicrophone = state.running && !state.microphoneReady && !state.muted
                    val primaryAction = when {
                        state.alertVisible -> ::stopAlert
                        legacyVisible -> onStop
                        startMicrophone -> onStart
                        else -> onTalk
                    }
                    val trigger = { if (swipeEnabled && !sectionDock) dockTap++; primaryAction() }
                    val triggerEnabled = legacyVisible || startMicrophone ||
                        (state.running && state.voiceKnown && state.connected && state.microphoneReady && state.captureReady &&
                            !state.muted && !state.inhibited && state.talkAllowed && state.talkReady)
                    if (sectionDock) FilledTonalButton(onClick = trigger, enabled = triggerEnabled,
                        modifier = Modifier.heightIn(min = 48.dp).testTag("talk").semantics {
                            contentDescription = if (startMicrophone) "Start microphone" else "Trigger assistant"
                            stateDescription = state.status
                        }, shape = RoundedCornerShape(12.dp), contentPadding = PaddingValues(horizontal = 12.dp),
                        colors = ButtonDefaults.filledTonalButtonColors(containerColor = colors.primaryContainer,
                            contentColor = colors.onPrimaryContainer)) {
                        Text(if (startMicrophone) "Start mic" else "Assist")
                    } else FilledIconButton(onClick = trigger,
                        enabled = triggerEnabled,
                        colors = IconButtonDefaults.filledIconButtonColors(containerColor = colors.primaryContainer,
                            contentColor = colors.onPrimaryContainer),
                        modifier = Modifier.size(if (pendingWake) 56.dp else 64.dp)
                            .testTag(if (legacyVisible) "stop" else "talk").semantics {
                            contentDescription = when {
                                state.alertVisible -> "Stop alert"
                                legacyVisible -> "Stop voice turn"
                                startMicrophone -> "Start microphone"
                                else -> "Trigger assistant"
                            }
                            val status = state.status
                            stateDescription = when {
                                !state.microphoneVisible -> status
                                state.monitorId != 0L -> if (state.waveform.isNotEmpty()) "Remote mic on" else "Remote mic starting"
                                state.outputState in setOf("playing", "draining") -> "Mic on · $status"
                                state.phase == "working" -> "Mic on · Processing"
                                status.startsWith("Listening") -> status
                                else -> "Mic on"
                            }
                            if (legacyVisible) liveRegion = LiveRegionMode.Polite
                        }) {
                        if (legacyVisible) {
                            val color = LocalContentColor.current
                            Canvas(Modifier.size(18.dp)) { drawRoundRect(color, cornerRadius = CornerRadius(3.dp.toPx())) }
                        } else Icon(painterResource(R.drawable.ic_trigger_assistant), contentDescription = null)
                    }
                    if (showSecondary) FilledIconButton(onClick = { settingsVisible = true }, enabled = !legacyVisible,
                        colors = IconButtonDefaults.filledIconButtonColors(containerColor = colors.secondaryContainer,
                            contentColor = colors.onSecondaryContainer),
                        modifier = Modifier.size(56.dp).testTag("open-settings")) {
                        Icon(painterResource(R.drawable.ic_satellite_settings), contentDescription = "Settings")
                    }
                }
                Box(Modifier.fillMaxSize().semantics { if (overlayVisible) hideFromAccessibility() }
                    .focusProperties { canFocus = !overlayVisible }) {
                    if (dashboardContent != null) dashboardContent { dashboardSetupOpen = true }
                    else Dashboard(state, microphonePermissionGranted, onStart, onPairHomeAssistant,
                        dashboardAuth, settingsVisible || overlayVisible, displayOrigin, displayPages, swipeEnabled, reducedMotion,
                        nowPlaying = if (showMusic) ({ minimize ->
                            if (!voiceVisible) NowPlaying(music, onMusicCommand, state.audioInterrupted, landscape, minimize)
                        }) else null,
                        miniPlayer = { expand ->
                            if (!voiceVisible) Box(Modifier.fillMaxSize().systemBarsPadding().padding(horizontal = 16.dp)
                                .padding(bottom = if (landscape) 68.dp else 140.dp),
                                contentAlignment = if (landscape) AbsoluteAlignment.BottomLeft else Alignment.BottomCenter) {
                                MiniPlayer(music, onMusicCommand, state.audioInterrupted, expand)
                            }
                        }, dock = if (sectionDock) ({ expand ->
                            if (showControls) Surface(color = colors.surface, modifier = Modifier.fillMaxWidth().testTag("encore-dock")) {
                                Column(Modifier.navigationBarsPadding()) {
                                    HorizontalDivider()
                                    if (expand != null || runningTimers.isNotEmpty()) {
                                        Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                            if (expand == null) Spacer(Modifier.weight(1f))
                                            else MiniPlayer(music, onMusicCommand, state.audioInterrupted, expand, Modifier.weight(1f))
                                            if (runningTimers.isNotEmpty()) TimerButton(runningTimers, tile = true) { timersExpanded = true }
                                        }
                                        HorizontalDivider()
                                    }
                                    Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                        Column(Modifier.weight(1f)) {
                                            Text("Encore", style = MaterialTheme.typography.titleSmall)
                                            Text(if (state.muted) "Mic muted" else state.status,
                                                color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodySmall,
                                                maxLines = 1, overflow = TextOverflow.Ellipsis)
                                        }
                                        buttons()
                                    }
                                }
                            }
                        }) else null)
                }
                if (!sectionDock && showControls) {
                    val dock = Modifier.navigationBarsPadding().padding(if (round) 4.dp else 16.dp)
                    if (landscape) Column(Modifier.align(AbsoluteAlignment.CenterRight).then(dock),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(16.dp)) { buttons() }
                    else Row(Modifier.align(Alignment.BottomCenter).then(dock),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(16.dp)) { buttons() }
                }
            }
            if (legacyVisible || ringing) {
                VoiceEdgeGlow(state, reducedMotion, Modifier.matchParentSize(), onMonitorOverlay)
            }
            if (overlayVisible) {
                BackHandler(onBack = ::closePanel)
                ConversationOverlay(panel, state, runningTimers, pendingWake, reducedMotion, ::closePanel, onDismiss)
            } else if (sheetVisible) {
                BackHandler(onBack = if (ringing) ::stopAlert else ({ timersExpanded = false }))
                TimerSheet(state, runningTimers, ringing, pendingWake, Modifier.align(Alignment.BottomCenter)
                    .padding(horizontal = if (round) 0.dp else 12.dp, vertical = if (round) 0.dp else 8.dp)
                    .widthIn(max = 640.dp).fillMaxWidth().heightIn(max = maxHeight * if (ringing || runningTimers.isNotEmpty()) .65f else .5f),
                    onClose = { timersExpanded = false }, onStopAlert = ::stopAlert)
            } else if (legacyVisible) {
                BackHandler(onBack = if (state.alertVisible) ::stopAlert else onStop)
            } else if (settingsVisible) {
                // Keep Settings in the Activity window so a remote turn can take over without losing window focus.
                val choosing = pickerOrigin
                BackHandler(onBack = if (choosing != null) ::closePicker else ::closeSettings)
                Surface(Modifier.fillMaxSize().testTag("settings-screen").semantics { paneTitle = "Satellite settings" },
                    shape = if (round) MaterialTheme.shapes.extraLarge else RectangleShape) {
                    if (choosing != null) DashboardPicker(choosing, displayPages.takeIf { choosing == displayOrigin }.orEmpty(),
                        dashboardAuth, ::closePicker) { saveDisplay(choosing, it); closeSettings() }
                    else SettingsContent(state, noiseKey, musicToken, onMusicEnable, onMusicDisconnect, onMusicCommand, onUpdate, onBluetooth,
                        onUpdateRequest, dashboardAuth, onMakeHome, onOpenSystemSettings, onNotificationSettings, { closeSettings(); onSetup() },
                        onMusicRevoke, ::closeSettings,
                        displayOrigin, displayPages, { pickerOrigin = it }, { saveDisplay(displayOrigin, it) }, onForceAec3)
                }
            } else if (dashboardSetupVisible) {
                val choosing = pickerOrigin
                Surface(Modifier.fillMaxSize()) {
                    if (choosing == null) DashboardServerSetup(displayOrigin, { pickerOrigin = it }, { dashboardSetupOpen = false })
                    else {
                        BackHandler(onBack = ::closePicker)
                        DashboardPicker(choosing, displayPages.takeIf { choosing == displayOrigin }.orEmpty(),
                            dashboardAuth, ::closePicker, closeLabel = "Back") {
                            saveDisplay(choosing, it)
                            closePicker()
                            dashboardSetupOpen = false
                        }
                    }
                }
            } else if (pendingWake) {
                VoiceWakeCue(Modifier.align(Alignment.BottomCenter).navigationBarsPadding()
                    .padding(bottom = if (landscape) 8.dp else 82.dp))
            } else if (!sectionDock && runningTimers.isNotEmpty()) {
                TimerButton(runningTimers,
                    Modifier.align(Alignment.BottomCenter).navigationBarsPadding()
                        .padding(bottom = if (landscape) 12.dp else 84.dp)) { timersExpanded = true }
            }
            if (ringing) {
                MuteButton(state, onMuted, Modifier.align(Alignment.TopEnd).statusBarsPadding().padding(16.dp))
            }
            if (!displayCovered && !overlayVisible && state.problem.isNotEmpty()) {
                SatelliteNotice(state.problem, onDismiss, Modifier.align(Alignment.TopCenter).statusBarsPadding()
                    .padding(start = 20.dp, end = if (ringing) 84.dp else 20.dp, top = 4.dp, bottom = 4.dp))
            }
        }
        dashboardAuth?.attempt?.let { attempt ->
            val authOrigin = if (dashboardSetupOpen) pickerOrigin.takeIf { dashboardSetupVisible } else pickerOrigin ?: displayOrigin
            if (attempt.origin == authOrigin) DashboardEnrollmentDialog(state.name, attempt.origin, attempt.qr,
                attempt.candidate?.name(), attempt.error, onCancel = dashboardAuth::cancel,
                onAccept = { dashboardAuth.accept(attempt) }, onRetry = { dashboardAuth.start(attempt.origin) })
            else if (state.running) LaunchedEffect(attempt) { dashboardAuth.cancel() }
        }
    }
}

@Composable private fun TimerButton(timers: List<TimerCountdown>, modifier: Modifier = Modifier, tile: Boolean = false, open: () -> Unit) {
    val count = timers.size
    val target = modifier.heightIn(min = 48.dp).testTag("timer-chip")
        .semantics { contentDescription = if (count == 1) "Show running timer" else "Show $count running timers" }
    if (tile) OutlinedButton(onClick = open, modifier = target, shape = RoundedCornerShape(12.dp),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outlineVariant), contentPadding = PaddingValues(horizontal = 10.dp)) {
        Column {
            Text(timers.first().label, style = MaterialTheme.typography.titleSmall)
            Text(if (count == 1) "1 timer" else "$count timers", style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    } else FilledTonalButton(onClick = open, modifier = target) {
        Text("${timers.first().label} · ${if (count == 1) "1 timer" else "$count timers"}")
    }
}

@Composable internal fun SatelliteNotice(problem: String, onDismiss: () -> Unit, modifier: Modifier) {
    Surface(modifier, shape = RoundedCornerShape(12.dp)) {
        Row(Modifier.padding(horizontal = 12.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(problem, Modifier.weight(1f), color = MaterialTheme.colorScheme.error, maxLines = 2,
                overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis)
            IconButton(onClick = onDismiss, Modifier.semantics { contentDescription = "Dismiss notice" }) { Text("×", fontSize = 24.sp) }
        }
    }
}

@Composable private fun MuteButton(state: EncoreState, onMuted: (Boolean) -> Unit, modifier: Modifier = Modifier) {
    val colors = MaterialTheme.colorScheme
    FilledIconToggleButton(checked = state.muted, onCheckedChange = onMuted, enabled = state.microphoneReady || state.muted,
        colors = IconButtonDefaults.filledIconToggleButtonColors(containerColor = colors.secondaryContainer,
            contentColor = colors.onSecondaryContainer, checkedContainerColor = colors.errorContainer,
            checkedContentColor = colors.onErrorContainer),
        modifier = modifier.size(56.dp).testTag("privacy").semantics {
            contentDescription = if (state.muted) "Unmute mic" else "Mute mic"
            stateDescription = if (state.muted) "Microphone muted" else "Microphone unmuted"
        }) {
        MicrophoneGlyph(LocalContentColor.current)
    }
}

@Composable private fun MicrophoneGlyph(color: Color) {
    Canvas(Modifier.size(26.dp)) {
        val unit = size.width / 24
        val stroke = 1.8f * unit
        drawRoundRect(color, Offset(9 * unit, 3 * unit), Size(6 * unit, 11 * unit),
            CornerRadius(3 * unit), style = Stroke(stroke))
        drawArc(color, 0f, 180f, false, Offset(6 * unit, 6 * unit), Size(12 * unit, 12 * unit),
            style = Stroke(stroke, cap = StrokeCap.Round))
        drawLine(color, Offset(12 * unit, 18 * unit), Offset(12 * unit, 21 * unit), stroke, StrokeCap.Round)
        drawLine(color, Offset(9 * unit, 21 * unit), Offset(15 * unit, 21 * unit), stroke, StrokeCap.Round)
        drawLine(color, Offset(3 * unit, 3 * unit), Offset(21 * unit, 21 * unit), stroke, StrokeCap.Round)
    }
}

@Composable private fun NowPlaying(music: MusicState, command: (String) -> Unit, interrupted: Boolean,
    landscape: Boolean, minimize: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val artwork: @Composable (Modifier) -> Unit = { modifier ->
        val cover = music.artwork
        Surface(modifier, shape = RoundedCornerShape(12.dp), color = colors.primaryContainer) {
            if (cover != null) {
                Image(cover.asImageBitmap(), contentDescription = "Album cover",
                    modifier = Modifier.fillMaxSize(), contentScale = ContentScale.Fit)
            } else Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                MusicGlyph("track", colors.onPrimaryContainer, Modifier.size(76.dp))
            }
        }
    }
    val details: @Composable (Modifier) -> Unit = { modifier ->
        Column(modifier, horizontalAlignment = if (landscape) Alignment.Start else Alignment.CenterHorizontally) {
            val align = if (landscape) TextAlign.Start else TextAlign.Center
            Column(horizontalAlignment = if (landscape) Alignment.Start else Alignment.CenterHorizontally,
                modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite }) {
                Text(musicPlaybackLabel(music, interrupted), color = colors.primary,
                    style = MaterialTheme.typography.labelLarge)
                Spacer(Modifier.height(8.dp))
                Text(music.title.ifBlank { "Sendspin music" }, textAlign = align, color = colors.onSurface,
                    style = if (landscape) MaterialTheme.typography.displaySmall else MaterialTheme.typography.headlineMedium,
                    maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (music.artist.isNotBlank()) Text(music.artist, textAlign = align, color = colors.onSurfaceVariant,
                    style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Spacer(Modifier.height(16.dp))
            Row(verticalAlignment = Alignment.CenterVertically) {
                MusicIconButton(Mobile.SendspinPrevious, "Previous", Mobile.SendspinPrevious in music.commands, command)
                MusicPlayPause(music, interrupted, command, prominent = true)
                MusicIconButton(Mobile.SendspinNext, "Next", Mobile.SendspinNext in music.commands, command)
                MusicIconButton(Mobile.SendspinStop, "Stop music", true, command)
            }
        }
    }
    val round = LocalConfiguration.current.isScreenRound
    BoxWithConstraints(Modifier.fillMaxSize().background(colors.background)
        .statusBarsPadding().padding(top = 8.dp, bottom = if (round) 76.dp else 8.dp),
        contentAlignment = Alignment.Center) {
        val coverSize = if (landscape) minOf((maxWidth - 72.dp) * .42f, maxHeight * .62f, 440.dp)
            else minOf(maxWidth - 56.dp, maxHeight * .40f, 380.dp)
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(top = 8.dp, bottom = 12.dp)
            .testTag("now-playing"), horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(if (landscape) 24.dp else 12.dp)) {
            Row(Modifier.widthIn(max = 960.dp).fillMaxWidth().padding(horizontal = 20.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Text("Music", Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
                    color = colors.onBackground, maxLines = 1, overflow = TextOverflow.Ellipsis)
                DisplayTime(Modifier.testTag("now-playing-time"))
                IconButton(onClick = minimize, modifier = Modifier.size(48.dp)
                    .semantics { contentDescription = "Minimize" }) {
                    MusicGlyph("expand", colors.primary, Modifier.size(24.dp).rotate(180f))
                }
            }
            if (landscape) {
                Box(Modifier.fillMaxWidth().padding(horizontal = 20.dp), contentAlignment = Alignment.Center) {
                    Row(Modifier.widthIn(max = 960.dp).fillMaxWidth().padding(horizontal = 12.dp),
                        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(24.dp)) {
                        artwork(Modifier.size(coverSize))
                        details(Modifier.weight(1f))
                    }
                }
            } else {
                Column(Modifier.widthIn(max = 480.dp).fillMaxWidth().padding(horizontal = if (round) 8.dp else 28.dp),
                    horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    artwork(Modifier.size(coverSize))
                    details(Modifier.fillMaxWidth())
                }
            }
        }
    }
}

@Composable private fun MiniPlayer(music: MusicState, command: (String) -> Unit, interrupted: Boolean, expand: () -> Unit,
    modifier: Modifier = Modifier.widthIn(max = 360.dp)) {
    val colors = MaterialTheme.colorScheme
    Surface(modifier.fillMaxWidth().testTag("floating-player"),
        shape = RoundedCornerShape(12.dp), border = BorderStroke(1.dp, colors.outlineVariant), color = colors.surface) {
        BoxWithConstraints {
            val roomy = maxWidth >= 290.dp
            Row(Modifier.padding(start = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                TextButton(onClick = expand, modifier = Modifier.weight(1f).semantics { contentDescription = "Expand Now Playing" },
                    contentPadding = PaddingValues(horizontal = 6.dp)) {
                    if (roomy) {
                        val cover = music.artwork
                        if (cover != null) Image(cover.asImageBitmap(), null, Modifier.size(32.dp).clip(RoundedCornerShape(6.dp)))
                        else MusicGlyph("track", colors.primary)
                        Spacer(Modifier.width(6.dp))
                    }
                    Column(Modifier.weight(1f)) {
                        Text(music.title.ifBlank { "Sendspin music" }, color = colors.onSurface, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(musicPlaybackLabel(music, interrupted), style = MaterialTheme.typography.labelSmall,
                            color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    MusicGlyph("expand", colors.primary, Modifier.size(18.dp))
                }
                MusicPlayPause(music, interrupted, command, prominent = false)
                MusicIconButton(Mobile.SendspinStop, "Stop music", true, command)
            }
        }
    }
}

private fun musicPlaybackLabel(music: MusicState, interrupted: Boolean) = when {
    !music.playing -> "Paused"
    interrupted -> "Silent on this tablet"
    else -> "Now playing"
}

@Composable private fun MusicPlayPause(music: MusicState, interrupted: Boolean, command: (String) -> Unit, prominent: Boolean) {
    val resume = music.playing && interrupted
    val pause = music.playing && !interrupted
    val glyph = if (pause) Mobile.SendspinPause else Mobile.SendspinPlay
    val label = when {
        resume -> "Resume on this tablet"
        pause -> "Pause"
        else -> "Play"
    }
    val enabled = resume || glyph in music.commands
    if (prominent) {
        FilledIconButton(onClick = { command(if (resume) "resume" else glyph) }, enabled = enabled,
            modifier = Modifier.size(56.dp).semantics { contentDescription = label },
            colors = IconButtonDefaults.filledIconButtonColors(containerColor = MaterialTheme.colorScheme.primaryContainer,
                contentColor = MaterialTheme.colorScheme.onPrimaryContainer)) {
            MusicGlyph(glyph, LocalContentColor.current)
        }
    } else {
        MusicIconButton(glyph, label, enabled) { command(if (resume) "resume" else it) }
    }
}

@Composable private fun MusicIconButton(action: String, label: String, enabled: Boolean, command: (String) -> Unit) {
    IconButton(onClick = { command(action) }, enabled = enabled, modifier = Modifier.semantics { contentDescription = label },
        colors = IconButtonDefaults.iconButtonColors(contentColor = MaterialTheme.colorScheme.onSurface)) {
        MusicGlyph(action, LocalContentColor.current)
    }
}

@Composable private fun MusicGlyph(action: String, color: Color, modifier: Modifier = Modifier.size(24.dp)) {
    Canvas(modifier) {
        scale(size.width / 24f, size.height / 24f, pivot = Offset.Zero) {
            fun bar(x: Float, y: Float, width: Float, height: Float) =
                drawRoundRect(color, Offset(x, y), Size(width, height), CornerRadius(1.3f))
            fun triangle(base: Float, tip: Float) = drawPath(Path().apply {
                moveTo(base, 5f); lineTo(tip, 12f); lineTo(base, 19f); close()
            }, color)
            when (action) {
                Mobile.SendspinPlay -> triangle(8f, 19f)
                Mobile.SendspinPause -> { bar(6f, 5f, 4f, 14f); bar(14f, 5f, 4f, 14f) }
                Mobile.SendspinPrevious -> { bar(4f, 5f, 2f, 14f); triangle(19f, 7f) }
                Mobile.SendspinNext -> { triangle(5f, 17f); bar(18f, 5f, 2f, 14f) }
                Mobile.SendspinStop -> bar(6f, 6f, 12f, 12f)
                "expand" -> drawPath(Path().apply {
                    moveTo(5f, 15f); lineTo(12f, 8f); lineTo(19f, 15f)
                }, color, style = Stroke(width = 2f, cap = StrokeCap.Round))
                "track" -> {
                    bar(3f, 10f, 2.5f, 4f); bar(8f, 6f, 2.5f, 12f)
                    bar(13f, 3f, 2.5f, 18f); bar(18f, 8f, 2.5f, 8f)
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable private fun MusicControls(music: MusicState, command: (String) -> Unit, interrupted: Boolean) {
    Column(Modifier.fillMaxWidth()) {
        val inactiveStatus = when {
            music.stopped -> "Stopped on this tablet"
            music.groupPlayback == "stopped" -> "Stopped"
            music.groupPlayback == "paused" -> "Paused"
            music.playing && interrupted -> "Silent on this tablet"
            else -> ""
        }
        val status = inactiveStatus.ifEmpty { if (music.playing) "Now playing" else music.status }
        Text(music.title.ifEmpty { "Sendspin · $status" }, maxLines = 1, overflow = TextOverflow.Ellipsis,
            style = MaterialTheme.typography.titleMedium, modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        if (music.artist.isNotEmpty()) Text(music.artist, color = MaterialTheme.colorScheme.onSurfaceVariant,
            maxLines = 1, style = MaterialTheme.typography.bodySmall)
        if (music.title.isNotEmpty() && inactiveStatus.isNotEmpty()) Text(inactiveStatus, color = MaterialTheme.colorScheme.onSurfaceVariant)
        FlowRow {
            val resume = music.playing && interrupted && !music.stopped
            val pause = music.playing && !music.stopped
            val action = if (pause) Mobile.SendspinPause else Mobile.SendspinPlay
            TextButton(onClick = { command(if (resume) "resume" else action) },
                enabled = resume || action in music.commands || (music.stopped && music.playing)) {
                Text(if (resume) "Resume on this tablet" else if (pause) "Pause" else "Play")
            }
            TextButton(onClick = { command(Mobile.SendspinStop) }, enabled = !music.stopped) { Text("Stop music") }
            TextButton(onClick = { command(Mobile.SendspinPrevious) }, enabled = Mobile.SendspinPrevious in music.commands) { Text("Previous") }
            TextButton(onClick = { command(Mobile.SendspinNext) }, enabled = Mobile.SendspinNext in music.commands) { Text("Next") }
        }
    }
}

internal fun trustedNavigation(origin: String, value: String): Boolean {
    val a = Uri.parse(origin)
    val b = Uri.parse(value)
    return b.scheme in listOf("https", "http") && a.scheme == b.scheme && a.encodedAuthority == b.encodedAuthority && b.userInfo == null
}

@Composable private fun Dashboard(state: EncoreState, microphonePermissionGranted: Boolean,
    onRequestPermission: () -> Unit, onPairHomeAssistant: () -> Unit, auth: DashboardAuth?, settingsVisible: Boolean,
    origin: String, pages: List<DashboardPage>, swipeEnabled: Boolean, reducedMotion: Boolean,
    nowPlaying: (@Composable (minimize: () -> Unit) -> Unit)?, miniPlayer: @Composable (expand: () -> Unit) -> Unit,
    dock: (@Composable (expand: (() -> Unit)?) -> Unit)?) {
    val needsPermission = !state.running && !microphonePermissionGranted
    if (needsPermission || state.needsHomeAssistantSetup) {
        Box(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background).padding(bottom = 88.dp), contentAlignment = Alignment.Center) {
            Column(Modifier.widthIn(max = 560.dp).verticalScroll(rememberScrollState()).padding(24.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp)) {
                Text(if (needsPermission) "Set up Encore" else "Home Assistant setup",
                    style = MaterialTheme.typography.headlineMedium, color = MaterialTheme.colorScheme.onBackground)
                Text(when {
                    needsPermission -> "Allow microphone access for voice and local wake-word detection."
                    !state.running -> if (state.problem.isEmpty()) "Starting Encore…" else "Reopen Encore to try again."
                    state.esphome == "waiting" -> "In Home Assistant, go to Settings → Devices & services and add ${state.espHomeFriendlyName} under Discovered. You won't need to enter a key. The pairing window closes after two minutes."
                    state.esphome == "expired" -> "The pairing window expired. Start pairing again, then add the satellite in Home Assistant."
                    else -> "Pair on a trusted local network to add this satellite in Home Assistant without entering an encryption key."
                }, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (needsPermission) {
                    Button(onClick = onRequestPermission) { Text("Allow microphone access") }
                } else if (state.running && state.esphome != "waiting") {
                    Button(onClick = onPairHomeAssistant) { Text("Pair with Home Assistant") }
                }
            }
        }
    } else {
        DashboardCarousel(pages, swipeEnabled, reducedMotion, nowPlaying, miniPlayer,
            musicFocused = state.music.playing && !state.audioInterrupted && !state.voiceActive, dock = dock) { page, visible ->
            if (auth != null && auth.lostOrigin == origin) {
                DashboardSignInNeeded(onPhone = if (supportsDashboardBridge()) ({ auth.start(origin) }) else null,
                    onTablet = auth::manualSignIn)
            } else {
                var reload by remember { mutableIntStateOf(state.reload) }
                LaunchedEffect(state.reload) { if (visible) reload = state.reload }
                DashboardWebView(origin, origin + page.path, reload, auth, hidden = settingsVisible || !visible)
            }
        }
    }
}

@Composable
internal fun DashboardSignInNeeded(onPhone: (() -> Unit)?, onTablet: () -> Unit) {
    val scroll = if (LocalConfiguration.current.isScreenRound) Modifier.verticalScroll(rememberScrollState()) else Modifier
    Column(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.surface).then(scroll).padding(32.dp),
        verticalArrangement = Arrangement.Center) {
        Text("Dashboard sign-in needed", style = MaterialTheme.typography.headlineMedium, color = MaterialTheme.colorScheme.onSurface)
        Text("Sign in to Home Assistant again. Your dashboards are still saved.", color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (onPhone != null) Button(onClick = onPhone) { Text("Sign in with phone") }
        TextButton(onClick = onTablet) { Text("Sign in on tablet") }
    }
}

@Composable private fun SettingsContent(state: EncoreState, noiseKey: () -> String,
    musicToken: () -> String, onMusicEnable: (String?) -> Unit, onMusicDisconnect: () -> Unit,
    onMusicCommand: (String) -> Unit, onUpdate: () -> Unit, onBluetooth: () -> Unit,
    onUpdateRequest: (Boolean) -> Unit, auth: DashboardAuth?,
    onMakeHome: (() -> Unit)?, onOpenSystemSettings: () -> Unit,
    onNotificationSettings: () -> Unit, onSetup: () -> Unit, onMusicRevoke: () -> Unit, close: () -> Unit,
    displayOrigin: String, displayPages: List<DashboardPage>, chooseDashboards: (String) -> Unit,
    updateDashboards: (List<DashboardPage>) -> Unit, onForceAec3: ((Boolean) -> Unit)?) {
    var details by remember { mutableStateOf(false) }
    val dashboardSignIn = auth?.takeIf { displayOrigin.startsWith("https://") && supportsDashboardBridge() }
    val account = dashboardSignIn?.saved?.takeIf { it.origin() == displayOrigin }
    Column(Modifier.fillMaxSize().systemBarsPadding().imePadding(), horizontalAlignment = Alignment.CenterHorizontally) {
        Row(Modifier.widthIn(max = 640.dp).fillMaxWidth().padding(horizontal = 20.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("Satellite settings", Modifier.weight(1f).semantics { heading() }, style = MaterialTheme.typography.headlineSmall)
            TextButton(onClick = close) { Text("Done") }
        }
        Column(Modifier.widthIn(max = 640.dp).fillMaxWidth().verticalScroll(rememberScrollState()).padding(start = 20.dp, end = 20.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Surface(Modifier.fillMaxWidth(), shape = MaterialTheme.shapes.large, color = MaterialTheme.colorScheme.primaryContainer) {
                Column(Modifier.padding(horizontal = 20.dp, vertical = 16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text(state.status, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = MaterialTheme.typography.titleLarge)
                    Text(state.name, style = MaterialTheme.typography.bodyMedium)
                }
            }
            if (state.music.enabled && !state.music.awaitingServer) MusicControls(state.music, onMusicCommand, state.audioInterrupted)
            HorizontalDivider()
            Column {
                Text("Device", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                SettingsAction("Device setup", onClick = onSetup)
                SettingsAction("Open system settings", onClick = onOpenSystemSettings)
                if (onMakeHome != null) SettingsAction("Make Encore Home", "Open Encore when you press Home.", onClick = onMakeHome)
                SettingsAction("Manage notifications") { close(); onNotificationSettings() }
                SettingsAction("Bluetooth proxy", onClick = onBluetooth)
            }
            if (onForceAec3 != null) {
                HorizontalDivider()
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f).padding(end = 16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("Echo cancellation (Dev)", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                        Text(if (state.forceAec3) "Prefer WebRTC AEC3" else "Prefer Android AEC",
                            style = MaterialTheme.typography.bodyMedium)
                        Text(when {
                            !state.microphoneReady -> "Applies when the microphone starts."
                            state.usingAndroidAec -> "Active: Android AEC"
                            state.forceAec3 -> "Active: WebRTC AEC3"
                            else -> "Active: WebRTC AEC3 (Android AEC unavailable)"
                        }, style = MaterialTheme.typography.bodySmall)
                    }
                    Switch(checked = state.forceAec3, onCheckedChange = onForceAec3,
                        modifier = Modifier.semantics { contentDescription = "Use WebRTC AEC3" })
                }
            }
            HorizontalDivider()
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("Device ownership", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                DeviceOwnerSettings()
            }
            HorizontalDivider()
            Column {
                Text("Firmware updates", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                Text(if (state.running) state.updateStatus.ifBlank { "Not checked yet" } else "Start the satellite to check for updates.",
                    Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = MaterialTheme.typography.bodySmall)
                TextButton(enabled = state.running && !state.updateBusy, onClick = { onUpdateRequest(false) }) { Text("Check for updates") }
                if (state.running && state.updateAvailable) {
                    TextButton(enabled = !state.updateBusy, onClick = { onUpdateRequest(true) }) { Text("Install update") }
                }
                SettingsAction("Review downloaded update", onClick = onUpdate)
            }
            HorizontalDivider()
            DashboardSettings(displayOrigin, displayPages, chooseDashboards, updateDashboards)
            if (dashboardSignIn != null) {
                account?.let { Text("Signed in as ${it.name()}", style = MaterialTheme.typography.bodyMedium) }
                TextButton(onClick = { close(); dashboardSignIn.start(displayOrigin) }) { Text("Sign in with phone") }
            }
            HorizontalDivider()
            SettingsAction(if (details) "Hide connection details" else "Connection details",
                if (details) null else "Sendspin and pairing keys",
                Modifier.semantics { stateDescription = if (details) "Expanded" else "Collapsed" }) { details = !details }
            if (details) {
                var secret by remember { mutableStateOf("") }
                var musicSecret by remember { mutableStateOf("") }
                var revoke by remember { mutableStateOf(false) }
                var serverDraft by remember { mutableStateOf<String?>(null) }
                serverDraft?.let { draft ->
                    val endpoint = MusicEndpoint.manual(draft)
                    DisplayAlertDialog(onDismissRequest = { serverDraft = null }, title = { Text("Specify a Sendspin server") },
                        text = {
                            OutlinedTextField(draft, { serverDraft = it }, label = { Text("Host and port") },
                                modifier = Modifier.fillMaxWidth(), singleLine = true, isError = draft.isNotBlank() && endpoint == null,
                                supportingText = { Text("Enter host:port, optionally followed by a path. Example: music.local:8927") })
                        },
                        confirmButton = {
                            TextButton(enabled = endpoint != null, onClick = { endpoint?.let { serverDraft = null; onMusicEnable(it.setting) } }) {
                                Text("Save and connect")
                            }
                        },
                        dismissButton = { TextButton(onClick = { serverDraft = null }) { Text("Cancel") } })
                }
                if (revoke) DisplayAlertDialog(onDismissRequest = { revoke = false }, title = { Text("Revoke Sendspin pairing?") },
                    text = { Text("Music turns off, all trusted servers are removed, and the old pairing token stops working.") },
                    confirmButton = { TextButton(onClick = { revoke = false; musicSecret = ""; onMusicRevoke() }) { Text("Revoke pairing") } },
                    dismissButton = { TextButton(onClick = { revoke = false }) { Text("Cancel") } })
                Text("Sendspin", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                val status = if (state.music.enabled) "Sendspin · ${state.music.status}"
                    else if (state.manualMusicServer == null) "Off · finds a Sendspin server on this network when enabled" else "Off"
                Text(status, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (state.musicProblem.isNotEmpty()) {
                    Text(state.musicProblem, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = MaterialTheme.colorScheme.error)
                }
                state.manualMusicServer?.let { Text("Server: $it", color = MaterialTheme.colorScheme.onSurfaceVariant) }
                if (state.music.enabled) SettingsAction("Turn off music", onClick = onMusicDisconnect)
                else SettingsAction("Enable music") { onMusicEnable(state.manualMusicServer) }
                SettingsAction(if (state.manualMusicServer == null) "Specify server" else "Edit server") {
                    serverDraft = state.manualMusicServer.orEmpty()
                }
                if (state.manualMusicServer != null) SettingsAction("Connect by auto-discovery") { onMusicEnable(null) }
                Text("Pairing and recovery", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                if (!state.needsHomeAssistantSetup) {
                    SettingsAction("Reveal ESPHome encryption key") { secret = noiseKey() }
                }
                if (secret.isNotEmpty()) SelectionContainer { Text(secret, style = MaterialTheme.typography.bodySmall) }
                SettingsAction(if (musicSecret.isEmpty()) "Reveal Sendspin pairing token" else "Hide Sendspin pairing token") {
                    musicSecret = if (musicSecret.isEmpty()) musicToken() else ""
                }
                if (musicSecret.isNotEmpty()) SelectionContainer { Text(musicSecret, style = MaterialTheme.typography.bodySmall) }
                SettingsAction("Revoke all Sendspin trust") { revoke = true }
                account?.let { Text("Dashboard session ID: ${it.clientID()}", style = MaterialTheme.typography.bodySmall) }
            }
        }
    }
}

@Composable private fun SettingsAction(label: String, detail: String? = null, modifier: Modifier = Modifier, onClick: () -> Unit) {
    Column(modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick)
        .heightIn(min = 48.dp).padding(vertical = 8.dp), verticalArrangement = Arrangement.Center) {
        Text(label, style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.primary)
        if (detail != null) Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}
