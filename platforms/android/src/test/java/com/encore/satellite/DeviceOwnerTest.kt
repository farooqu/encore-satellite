package com.encore.satellite

import android.app.Activity
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Intent
import android.content.pm.PackageManager
import android.os.UserManager
import android.provider.Settings
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.lifecycle.Lifecycle
import androidx.test.core.app.ActivityScenario
import com.github.takahirom.roborazzi.ExperimentalRoborazziApi
import com.github.takahirom.roborazzi.RoborazziOptions
import com.github.takahirom.roborazzi.RoborazziTaskType
import com.github.takahirom.roborazzi.captureRoboImage
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [32], qualifiers = "w412dp-h720dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DeviceOwnerTest {
    @get:Rule val compose = createEmptyComposeRule()
    private val app get() = RuntimeEnvironment.getApplication()
    private val admin get() = ComponentName(app, EncoreDeviceAdminReceiver::class.java)
    private val policy get() = shadowOf(app.getSystemService(DevicePolicyManager::class.java))

    @Test fun remoteAdbRequiresOwnershipAndAnOffDefaultAndroidCanConfirm() {
        val usb = Settings.Global.ADB_ENABLED
        val wireless = "adb_wifi_enabled"
        shadowOf(app.packageManager).setSystemFeature(PackageManager.FEATURE_WIFI, true)
        Settings.Global.putInt(app.contentResolver, usb, 1)
        Settings.Global.putInt(app.contentResolver, wireless, 0)
        DeviceOwnerAdb(app) {}.use {
            assertEquals(-1, it.adbState(false))
            assertEquals(-1, it.adbState(true))
            assertEquals(1, Settings.Global.getInt(app.contentResolver, usb))
        }

        policy.setDeviceOwner(admin)
        DeviceOwnerAdb(app) {}.use {
            // Robolectric's DPM write is a no-op. Don't expose a switch as Off if Android still reads On.
            assertEquals(-1, it.adbState(false))
            assertEquals(0, it.adbState(true))
        }

        Settings.Global.putInt(app.contentResolver, usb, 0)
        Settings.Global.putInt(app.contentResolver, wireless, 1)
        DeviceOwnerAdb(app) {}.use {
            assertEquals(0, it.adbState(false))
            assertEquals(1, it.adbState(true)) // Don't reinitialize an already configured transport on restart.
        }
        Settings.Global.putInt(app.contentResolver, wireless, -1)
        DeviceOwnerAdb(app) {}.use { assertEquals(-1, it.adbState(true)) }
    }

    @Test fun systemProvisioningCannotSelectAWorkProfileOrCompleteWithoutOwnership() {
        val modeAction = DevicePolicyManager.ACTION_GET_PROVISIONING_MODE
        val complianceAction = DevicePolicyManager.ACTION_ADMIN_POLICY_COMPLIANCE
        val fullyManaged = DevicePolicyManager.PROVISIONING_MODE_FULLY_MANAGED_DEVICE
        val workProfile = DevicePolicyManager.PROVISIONING_MODE_MANAGED_PROFILE
        for (action in listOf(modeAction, complianceAction)) {
            val handler = app.packageManager.queryIntentActivities(Intent(action).setPackage(app.packageName),
                PackageManager.MATCH_DEFAULT_ONLY).single().activityInfo
            assertEquals("android.permission.BIND_DEVICE_ADMIN", handler.permission)
        }
        assertEquals("android.permission.BIND_DEVICE_ADMIN", app.packageManager.getReceiverInfo(admin, 0).permission)
        fun result(action: String, vararg modes: Int) = Robolectric.buildActivity(DeviceOwnerProvisioningActivity::class.java,
            Intent(action).putIntegerArrayListExtra(DevicePolicyManager.EXTRA_PROVISIONING_ALLOWED_PROVISIONING_MODES,
                ArrayList(modes.toList()))).create().use { controller ->
            val activity = controller.get()
            assertTrue(activity.isFinishing)
            shadowOf(activity).let { it.resultCode to it.resultIntent }
        }

        assertEquals(Activity.RESULT_CANCELED, result(modeAction, workProfile).first)
        val (code, data) = result(modeAction, workProfile, fullyManaged)
        assertEquals(Activity.RESULT_OK, code)
        assertEquals(fullyManaged, data.getIntExtra(DevicePolicyManager.EXTRA_PROVISIONING_MODE, -1))
        assertEquals(Activity.RESULT_CANCELED, result(complianceAction).first)
        policy.setProfileOwner(admin)
        assertEquals(Activity.RESULT_CANCELED, result(complianceAction).first)
        policy.setDeviceOwner(admin)
        Settings.Global.putInt(app.contentResolver, Settings.Global.ADB_ENABLED, 0)
        assertEquals(Activity.RESULT_OK, result(complianceAction).first)
        assertEquals(0, Settings.Global.getInt(app.contentResolver, Settings.Global.ADB_ENABLED))
    }

    @OptIn(ExperimentalRoborazziApi::class)
    @Test fun settingsShowOwnershipAndReadUsbStateFromAndroid() {
        shadowOf(app).apply {
            declareComponentUnbindable(ComponentName(app, EncoreService::class.java))
            setUnbindServiceCallsOnServiceDisconnected(false)
        }
        fun node(label: String) = compose.onNodeWithText(label)
        fun capture(state: String, bottom: String) {
            node("Device ownership").performScrollTo().assertIsDisplayed()
            node(bottom).performScrollTo().assertIsDisplayed()
            val directory = File("build/reports/screenshots").also { it.mkdirs() }
            compose.onAllNodes(isRoot()).onLast().captureRoboImage(File(directory, "android-device-owner-$state.png"),
                RoborazziOptions(taskType = RoborazziTaskType.Record))
        }
        ActivityScenario.launch(MainActivity::class.java).use { scenario ->
            compose.onNodeWithTag("satellite-display").performTouchInput { click(Offset(width * .9f, height * .2f)) }
            compose.onNodeWithTag("open-settings").performClick()
            node("Encore is not the device owner").performScrollTo().assertIsDisplayed()
            node("Turn on USB debugging").assertDoesNotExist()
            node("Turn off USB debugging").assertDoesNotExist()
            capture("unmanaged", "Optional fully managed enrollment is done through Android provisioning, not an APK install.")

            scenario.moveToState(Lifecycle.State.STARTED)
            scenario.onActivity {
                policy.setDeviceOwner(admin)
                Settings.Global.putInt(it.contentResolver, Settings.Global.ADB_ENABLED, 0)
            }
            scenario.moveToState(Lifecycle.State.RESUMED)
            node("Encore is the device owner").performScrollTo().assertIsDisplayed()
            node("USB debugging setting: Off").performScrollTo().assertIsDisplayed()
            capture("usb-off", "Turn on USB debugging")

            // Robolectric has no policy service for setGlobalSetting: a no-op must not look successful.
            node("Turn on USB debugging").performScrollTo().performClick()
            node("USB debugging setting: Off").performScrollTo().assertIsDisplayed()
            capture("unconfirmed", "Android did not confirm the USB debugging change.")

            scenario.moveToState(Lifecycle.State.STARTED)
            scenario.onActivity { Settings.Global.putInt(it.contentResolver, Settings.Global.ADB_ENABLED, 1) }
            scenario.moveToState(Lifecycle.State.RESUMED)
            node("USB debugging setting: On").performScrollTo().assertIsDisplayed()
            capture("usb-on", "Turn off USB debugging")

            scenario.moveToState(Lifecycle.State.STARTED)
            scenario.onActivity {
                it.getSystemService(DevicePolicyManager::class.java).addUserRestriction(admin, UserManager.DISALLOW_DEBUGGING_FEATURES)
            }
            scenario.moveToState(Lifecycle.State.RESUMED)
            node("Turn off USB debugging").assertDoesNotExist()
            capture("restricted", "Android policy restricts debugging.")
        }
    }
}
