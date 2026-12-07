package com.encore.satellite

import android.app.AlertDialog.Builder
import android.view.View.MeasureSpec
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.offset
import androidx.compose.ui.window.DialogProperties
import kotlin.math.ceil

// A square inscribed in a circle is about 70.7% of its diameter. Leave
// a little extra room so controls don't touch the bezel at its corners.
internal const val ROUND_SAFE_FRACTION = .68f

/** Apply to a full-window container, outside its content and scrolling. */
@Composable internal fun Modifier.roundSafeArea(): Modifier {
    if (!LocalConfiguration.current.isScreenRound) return this
    return layout { measurable, constraints ->
        val x = ceil(constraints.maxWidth * (1f - ROUND_SAFE_FRACTION) / 2).toInt()
        val y = ceil(constraints.maxHeight * (1f - ROUND_SAFE_FRACTION) / 2).toInt()
        val content = measurable.measure(constraints.offset(-2 * x, -2 * y))
        layout(content.width + 2 * x, content.height + 2 * y) { content.place(x, y) }
    }
}

@Composable internal fun DisplayAlertDialog(onDismissRequest: () -> Unit, title: @Composable () -> Unit,
    text: @Composable () -> Unit, confirmButton: @Composable () -> Unit, dismissButton: @Composable () -> Unit) {
    val configuration = LocalConfiguration.current
    val round = configuration.isScreenRound
    AlertDialog(onDismissRequest = onDismissRequest, title = title,
        text = { Column(Modifier.verticalScroll(rememberScrollState())) { text() } },
        confirmButton = confirmButton, dismissButton = dismissButton,
        modifier = if (round) Modifier.sizeIn(maxWidth = configuration.screenWidthDp.dp * ROUND_SAFE_FRACTION,
            maxHeight = configuration.screenHeightDp.dp * ROUND_SAFE_FRACTION) else Modifier,
        properties = DialogProperties(usePlatformDefaultWidth = !round))
}

internal fun Builder.showInDisplay() {
    val dialog = show()
    val resources = context.resources
    val configuration = resources.configuration
    if (!configuration.isScreenRound) return
    val width = (configuration.screenWidthDp * resources.displayMetrics.density * ROUND_SAFE_FRACTION).toInt()
    val height = (configuration.screenHeightDp * resources.displayMetrics.density * ROUND_SAFE_FRACTION).toInt()
    dialog.window?.let { window ->
        val decor = window.decorView
        decor.measure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(height, MeasureSpec.AT_MOST))
        window.setLayout(width, minOf(decor.measuredHeight, height))
    }
}
