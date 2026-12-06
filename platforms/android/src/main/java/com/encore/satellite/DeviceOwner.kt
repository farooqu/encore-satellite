package com.encore.satellite

import android.app.Activity
import android.app.admin.DeviceAdminReceiver
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.database.ContentObserver
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.UserManager
import android.provider.Settings
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.lifecycle.compose.LifecycleResumeEffect
import com.encore.engine.mobile.AdbHost

class EncoreDeviceAdminReceiver : DeviceAdminReceiver()

class DeviceOwnerProvisioningActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        when (intent.action) {
            DevicePolicyManager.ACTION_GET_PROVISIONING_MODE -> {
                val fullyManaged = DevicePolicyManager.PROVISIONING_MODE_FULLY_MANAGED_DEVICE
                val allowed = if (Build.VERSION.SDK_INT >= 31) {
                    fullyManaged in intent.getIntegerArrayListExtra(DevicePolicyManager.EXTRA_PROVISIONING_ALLOWED_PROVISIONING_MODES).orEmpty()
                } else Build.VERSION.SDK_INT >= 29
                if (allowed) {
                    setResult(RESULT_OK, Intent().putExtra(DevicePolicyManager.EXTRA_PROVISIONING_MODE, fullyManaged))
                }
            }
            DevicePolicyManager.ACTION_ADMIN_POLICY_COMPLIANCE -> {
                // Enrollment grants ownership only. It never changes debugging or starts Encore.
                if (isEncoreDeviceOwner()) setResult(RESULT_OK)
            }
        }
        finish()
    }
}

internal fun Context.isEncoreDeviceOwner() =
    getSystemService(DevicePolicyManager::class.java)?.isDeviceOwnerApp(packageName) == true

// Android 11+ AOSP DevicePolicyManager allowlists this setting. It has no public SDK constant.
private const val WIRELESS_ADB = "adb_wifi_enabled"

private fun Context.adbEnabled(setting: String): Boolean? = try {
    when (Settings.Global.getInt(contentResolver, setting, if (setting == Settings.Global.ADB_ENABLED) 0 else -1)) {
        0 -> false
        1 -> true
        else -> null
    }
} catch (_: SecurityException) {
    null
}

private fun Context.isDebuggingRestricted() = getSystemService(UserManager::class.java)
    ?.hasUserRestriction(UserManager.DISALLOW_DEBUGGING_FEATURES) == true

@Suppress("DEPRECATION") // Android still allowlists these settings for Device Owner.
private fun Context.setAdbSetting(setting: String, enabled: Boolean): Boolean {
    if (!isEncoreDeviceOwner() || isDebuggingRestricted()) return false
    return try {
        val policy = getSystemService(DevicePolicyManager::class.java) ?: return false
        policy.setGlobalSetting(ComponentName(this, EncoreDeviceAdminReceiver::class.java),
            setting, if (enabled) "1" else "0")
        adbEnabled(setting) == enabled
    } catch (_: SecurityException) {
        false
    } catch (_: IllegalArgumentException) {
        false
    } catch (_: UnsupportedOperationException) {
        false
    }
}

internal class DeviceOwnerAdb(private val context: Context, onChange: () -> Unit) : AdbHost, AutoCloseable {
    private val usb = initialize(Settings.Global.ADB_ENABLED)
    private val wireless = Build.VERSION.SDK_INT >= 30 && (
        context.packageManager.hasSystemFeature(PackageManager.FEATURE_WIFI) ||
            (Build.VERSION.SDK_INT >= 33 && context.packageManager.hasSystemFeature(PackageManager.FEATURE_ETHERNET))) &&
        initialize(WIRELESS_ADB)
    private val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
        override fun onChange(selfChange: Boolean) { onChange() }
    }

    init {
        if (usb) context.contentResolver.registerContentObserver(Settings.Global.getUriFor(Settings.Global.ADB_ENABLED), false, observer)
        if (wireless) context.contentResolver.registerContentObserver(Settings.Global.getUriFor(WIRELESS_ADB), false, observer)
    }

    private fun initialize(setting: String): Boolean {
        if (read(setting) == null) return false
        val prefs = context.getSharedPreferences("device-owner-adb", Context.MODE_PRIVATE)
        if (!prefs.getBoolean(setting, false)) {
            // Apply a safe initial setting, not a startup rule that fights later choices.
            if (!context.setAdbSetting(setting, false)) return false
            prefs.edit().putBoolean(setting, true).apply()
        }
        return true
    }

    private fun read(setting: String): Boolean? =
        if (context.isEncoreDeviceOwner() && !context.isDebuggingRestricted()) context.adbEnabled(setting) else null

    override fun adbState(wireless: Boolean): Int {
        if (!(if (wireless) this.wireless else usb)) return -1
        return when (read(if (wireless) WIRELESS_ADB else Settings.Global.ADB_ENABLED)) {
            true -> 1
            false -> 0
            null -> -1
        }
    }

    override fun setAdbEnabled(wireless: Boolean, enabled: Boolean) {
        if (adbState(wireless) >= 0) context.setAdbSetting(if (wireless) WIRELESS_ADB else Settings.Global.ADB_ENABLED, enabled)
    }

    override fun close() {
        if (usb || wireless) context.contentResolver.unregisterContentObserver(observer)
    }
}

@Composable internal fun DeviceOwnerSettings() {
    val context = LocalContext.current
    var owner by remember(context) { mutableStateOf(context.isEncoreDeviceOwner()) }
    var usbEnabled by remember(context) { mutableStateOf(if (owner) context.adbEnabled(Settings.Global.ADB_ENABLED) else null) }
    var blocked by remember(context) { mutableStateOf(owner && context.isDebuggingRestricted()) }
    var failed by remember(context) { mutableStateOf(false) }
    fun refresh() {
        val currentOwner = context.isEncoreDeviceOwner()
        val currentUsb = if (currentOwner) context.adbEnabled(Settings.Global.ADB_ENABLED) else null
        val currentBlocked = currentOwner && context.isDebuggingRestricted()
        if (owner != currentOwner || usbEnabled != currentUsb || blocked != currentBlocked) failed = false
        owner = currentOwner
        usbEnabled = currentUsb
        blocked = currentBlocked
    }
    LifecycleResumeEffect(context) {
        refresh()
        val resolver = context.contentResolver
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) { refresh() }
        }
        // Ordinary installs need not observe or read debugging state.
        val observing = owner
        if (observing) resolver.registerContentObserver(Settings.Global.getUriFor(Settings.Global.ADB_ENABLED), false, observer)
        onPauseOrDispose { if (observing) resolver.unregisterContentObserver(observer) }
    }

    Text(if (owner) "Encore is the device owner" else "Encore is not the device owner",
        style = MaterialTheme.typography.bodyLarge)
    if (!owner) {
        Text("Optional fully managed enrollment is done through Android provisioning, not an APK install.",
            style = MaterialTheme.typography.bodySmall)
        return
    }
    val enabled = usbEnabled
    Text(when (enabled) {
        true -> "USB debugging setting: On"
        false -> "USB debugging setting: Off"
        null -> "USB debugging setting: Unavailable"
    }, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = MaterialTheme.typography.bodySmall)
    if (blocked) {
        Text("Android policy restricts debugging.", style = MaterialTheme.typography.bodySmall)
    } else if (enabled != null) {
        Text(if (enabled) "Turning this off can disconnect USB ADB." else "Only authorize computers you trust.",
            style = MaterialTheme.typography.bodySmall)
        TextButton(onClick = {
            val confirmed = context.setAdbSetting(Settings.Global.ADB_ENABLED, !enabled)
            refresh()
            failed = !confirmed
        }) { Text(if (enabled) "Turn off USB debugging" else "Turn on USB debugging") }
    }
    if (failed) Text("Android did not confirm the USB debugging change.",
        Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = MaterialTheme.colorScheme.error)
}
