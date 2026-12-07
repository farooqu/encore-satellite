package com.encore.satellite

import android.Manifest
import android.app.admin.DevicePolicyManager
import android.app.role.RoleManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.PackageManager.PERMISSION_DENIED
import android.content.pm.PackageManager.PERMISSION_GRANTED
import android.os.Process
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
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowRoleManager
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], qualifiers = "w360dp-h640dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class AndroidHomeTest {
    @get:Rule val compose = createEmptyComposeRule()

    @OptIn(ExperimentalRoborazziApi::class)
    @Suppress("DEPRECATION") // Deliver the result Android sends to the Activity Result Registry.
    @Test fun microphoneAndNotificationsAreSeparateAndDenialDoesNotRepeatOnRecreation() {
        val app = RuntimeEnvironment.getApplication()
        val android = shadowOf(app)
        android.declareComponentUnbindable(ComponentName(app, EncoreService::class.java))
        android.setUnbindServiceCallsOnServiceDisconnected(false)
        app.getSharedPreferences("setup", Context.MODE_PRIVATE).edit().putString("stage", SetupStage.CORE.name).commit()
        android.denyPermissions(Manifest.permission.RECORD_AUDIO, Manifest.permission.POST_NOTIFICATIONS)
        ActivityScenario.launch(MainActivity::class.java).use { scenario ->
            val microphone = compose.onNodeWithText("Allow microphone access")
            val appPermissions = compose.onNodeWithText("Open app permissions")
            appPermissions.assertDoesNotExist()
            microphone.performClick()
            scenario.onActivity { activity ->
                val request = shadowOf(activity).lastRequestedPermission
                activity.onRequestPermissionsResult(request.requestCode, emptyArray(), intArrayOf())
            }
            appPermissions.assertDoesNotExist()
            microphone.performClick()
            scenario.onActivity { activity ->
                val request = shadowOf(activity).lastRequestedPermission
                assertArrayEquals(arrayOf(Manifest.permission.RECORD_AUDIO), request.requestedPermissions)
                shadowOf(activity.packageManager).setShouldShowRequestPermissionRationale(Manifest.permission.RECORD_AUDIO, true)
                activity.onRequestPermissionsResult(request.requestCode, request.requestedPermissions, intArrayOf(PERMISSION_DENIED))
            }
            microphone.assertIsDisplayed()
            appPermissions.assertDoesNotExist()
            microphone.performClick()
            scenario.onActivity { activity ->
                val request = shadowOf(activity).lastRequestedPermission
                assertArrayEquals(arrayOf(Manifest.permission.RECORD_AUDIO), request.requestedPermissions)
                shadowOf(activity.packageManager).setShouldShowRequestPermissionRationale(Manifest.permission.RECORD_AUDIO, false)
                activity.onRequestPermissionsResult(request.requestCode, request.requestedPermissions, intArrayOf(PERMISSION_DENIED))
            }
            scenario.recreate()
            microphone.assertDoesNotExist()
            appPermissions.assertIsDisplayed()
            val directory = File("build/reports/screenshots").also { it.mkdirs() }
            compose.onAllNodes(isRoot()).onLast().captureRoboImage(File(directory, "android-microphone-settings-fallback.png"),
                RoborazziOptions(taskType = RoborazziTaskType.Record))
            appPermissions.performClick()
            assertEquals(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, android.nextStartedActivity.action)
            scenario.moveToState(Lifecycle.State.STARTED)
            android.grantPermissions(Manifest.permission.RECORD_AUDIO)
            scenario.moveToState(Lifecycle.State.RESUMED)
            scenario.onActivity { assertEquals(PERMISSION_GRANTED, it.checkSelfPermission(Manifest.permission.RECORD_AUDIO)) }
            compose.onNodeWithText("Allow notifications").performClick()
            scenario.onActivity { activity ->
                val request = shadowOf(activity).lastRequestedPermission
                assertArrayEquals(arrayOf(Manifest.permission.POST_NOTIFICATIONS), request.requestedPermissions)
                activity.onRequestPermissionsResult(request.requestCode, request.requestedPermissions, intArrayOf(PERMISSION_DENIED))
            }
            scenario.recreate()
            compose.onNodeWithText("Home Assistant setup").assertIsDisplayed()
            compose.onNodeWithText("Allow notifications").assertDoesNotExist()
        }
    }

    @Test fun androidCanFindTheDashboardAsHomeAndAsAnOrdinaryApp() {
        val app = RuntimeEnvironment.getApplication()
        val dashboard = ComponentName(app, MainActivity::class.java)
        fun candidates(category: String, flags: Int) = app.packageManager.queryIntentActivities(
            Intent(Intent.ACTION_MAIN).addCategory(category).setPackage(app.packageName), flags)
            .map { ComponentName(it.activityInfo.packageName, it.activityInfo.name) }

        assertEquals(listOf(dashboard), candidates(Intent.CATEGORY_HOME, PackageManager.MATCH_DEFAULT_ONLY))
        assertEquals(listOf(dashboard), candidates(Intent.CATEGORY_LAUNCHER, 0))
        assertTrue(candidates(Intent.CATEGORY_LAUNCHER, PackageManager.MATCH_DEFAULT_ONLY).isEmpty())
    }

    @OptIn(ExperimentalRoborazziApi::class)
    @Test @Config(sdk = [29]) fun setupKeepsSystemSettingsAvailableAfterEncoreBecomesHome() {
        val app = RuntimeEnvironment.getApplication()
        val android = shadowOf(app)
        val previousHome = "com.android.launcher"
        ShadowRoleManager.addRoleHolder(RoleManager.ROLE_HOME, previousHome, Process.myUserHandle())
        android.declareComponentUnbindable(ComponentName(app, EncoreService::class.java))
        android.setUnbindServiceCallsOnServiceDisconnected(false)
        app.getSharedPreferences("setup", Context.MODE_PRIVATE).edit().putString("stage", SetupStage.EXTRAS.name).commit()
        ActivityScenario.launch(MainActivity::class.java).use { scenario ->
            val selected = compose.onNodeWithText("Encore is your Home app", substring = true)
            val makeHome = compose.onNodeWithText("Make Encore Home")
            val systemSettings = compose.onNodeWithText("Open system settings")
            selected.assertDoesNotExist()
            systemSettings.performScrollTo().performClick()
            assertEquals(Settings.ACTION_SETTINGS, android.nextStartedActivity.action)
            makeHome.performScrollTo().assertIsDisplayed()
            val directory = File("build/reports/screenshots").also { it.mkdirs() }
            val record = RoborazziOptions(taskType = RoborazziTaskType.Record)
            compose.onAllNodes(isRoot()).onLast().captureRoboImage(File(directory, "android-home-opt-in-setup.png"), record)
            makeHome.performClick()
            scenario.onActivity {
                val intent = shadowOf(it).nextStartedActivityForResult.intent
                assertEquals("android.app.role.action.REQUEST_ROLE", intent.action)
                assertEquals(RoleManager.ROLE_HOME, intent.getStringExtra("android.intent.extra.ROLE_NAME"))
            }
            scenario.moveToState(Lifecycle.State.STARTED)
            ShadowRoleManager.removeRoleHolder(RoleManager.ROLE_HOME, previousHome, Process.myUserHandle())
            ShadowRoleManager.addRoleHolder(RoleManager.ROLE_HOME, app.packageName, Process.myUserHandle())
            scenario.moveToState(Lifecycle.State.RESUMED)
            compose.onNodeWithText("Finish setup").performScrollTo().assertIsDisplayed()
            selected.performScrollTo().assertIsDisplayed()
            makeHome.assertDoesNotExist()
            systemSettings.performScrollTo().assertIsDisplayed()
            compose.onAllNodes(isRoot()).onLast().captureRoboImage(File(directory, "android-home-recovery-setup.png"), record)
            systemSettings.performClick()
            assertEquals(Settings.ACTION_SETTINGS, android.nextStartedActivity.action)
        }
    }

    @OptIn(ExperimentalRoborazziApi::class)
    @Test @Config(sdk = [29]) fun managedSetupDoesNotAskForRemoteInstallOptIn() {
        val app = RuntimeEnvironment.getApplication()
        val android = shadowOf(app)
        android.declareComponentUnbindable(ComponentName(app, EncoreService::class.java))
        android.setUnbindServiceCallsOnServiceDisconnected(false)
        shadowOf(app.getSystemService(DevicePolicyManager::class.java))
            .setDeviceOwner(ComponentName(app, EncoreDeviceAdminReceiver::class.java))
        app.getSharedPreferences("setup", Context.MODE_PRIVATE).edit().putString("stage", SetupStage.EXTRAS.name).commit()
        ActivityScenario.launch(MainActivity::class.java).use {
            compose.onNodeWithText("Choose Install in Encore Settings or Home Assistant", substring = true)
                .performScrollTo().assertIsDisplayed()
            compose.onNodeWithText("Remote install settings").assertDoesNotExist()
            val directory = File("build/reports/screenshots").also { it.mkdirs() }
            compose.onAllNodes(isRoot()).onLast().captureRoboImage(File(directory, "android-managed-update-setup.png"),
                RoborazziOptions(taskType = RoborazziTaskType.Record))
        }
    }

    @OptIn(ExperimentalRoborazziApi::class)
    @Test fun settingsLinksDirectlyToSystemSettingsAndNotificationControls() {
        val app = RuntimeEnvironment.getApplication()
        val android = shadowOf(app)
        ShadowRoleManager.addRoleHolder(RoleManager.ROLE_HOME, "com.android.launcher", Process.myUserHandle())
        android.declareComponentUnbindable(ComponentName(app, EncoreService::class.java))
        android.setUnbindServiceCallsOnServiceDisconnected(false)
        ActivityScenario.launch(MainActivity::class.java).use {
            fun openSettings() {
                compose.onNodeWithTag("satellite-display").performTouchInput { click(Offset(width * .9f, height * .2f)) }
                compose.onNodeWithTag("open-settings").performClick()
            }
            openSettings()
            val systemSettings = compose.onNodeWithText("Open system settings")
            val notificationSettings = compose.onNodeWithText("Manage notifications")
            systemSettings.assertIsDisplayed()
            compose.onNodeWithText("Make Encore Home").assertIsDisplayed()
            notificationSettings.assertIsDisplayed()
            compose.runOnIdle { assertNull("Opening Encore settings must not start the chooser", android.nextStartedActivity) }
            val directory = File("build/reports/screenshots").also { it.mkdirs() }
            compose.onAllNodes(isRoot()).onLast().captureRoboImage(File(directory, "android-home-recovery.png"),
                RoborazziOptions(taskType = RoborazziTaskType.Record))

            systemSettings.performTouchInput { click() }
            compose.onNodeWithTag("settings-screen").assertExists()
            compose.runOnIdle {
                val intent = android.nextStartedActivity
                assertEquals(Settings.ACTION_SETTINGS, intent.action)
                assertTrue(intent.flags and Intent.FLAG_ACTIVITY_NEW_TASK != 0)
            }
            notificationSettings.performTouchInput { click() }
            compose.runOnIdle {
                val intent = android.nextStartedActivity
                assertEquals(Settings.ACTION_APP_NOTIFICATION_SETTINGS, intent.action)
                assertEquals(app.packageName, intent.getStringExtra(Settings.EXTRA_APP_PACKAGE))
            }
        }
    }
}
