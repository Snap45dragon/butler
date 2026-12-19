package io.github.snap45dragon.butler

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.content.pm.PermissionInfo
import android.os.Build

/**
 * Local network access: Android 17 (and Samsung's Android 16) make it a runtime
 * permission in the Nearby devices group. Without it, connections to butler on the
 * home network just time out.
 */
const val LOCAL_NETWORK = "android.permission.ACCESS_LOCAL_NETWORK"

/** True when this phone treats [permission] as one the user must grant. */
fun Context.mustAsk(permission: String): Boolean {
    val info = runCatching { packageManager.getPermissionInfo(permission, 0) }.getOrNull() ?: return false
    val base = if (Build.VERSION.SDK_INT >= 28) info.protection else info.protectionLevel and PermissionInfo.PROTECTION_MASK_BASE
    return base == PermissionInfo.PROTECTION_DANGEROUS
}

fun Context.granted(permission: String) = checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

/** The permissions the app wants and doesn't have yet. */
fun Context.missingPermissions(): List<String> =
    listOf(Manifest.permission.RECORD_AUDIO, LOCAL_NETWORK, NOTIFICATIONS).filter { mustAsk(it) && !granted(it) }

/** Android 13's notification permission, by name so older SDK constants aren't needed. */
const val NOTIFICATIONS = "android.permission.POST_NOTIFICATIONS"

/** Why this phone won't ring, or null when it will (as far as the app can tell). */
fun Context.ringBlocked(): String? {
    val manager = getSystemService(android.app.NotificationManager::class.java)
    return when {
        !manager.areNotificationsEnabled() -> "Notifications are off for Butler, so it can't ring."
        Build.VERSION.SDK_INT >= 34 && !manager.canUseFullScreenIntent() ->
            "Allow full-screen notifications so the call shows on the lock screen."
        else -> null
    }
}

/** Whether this phone blocks the app from the home network. */
fun Context.localNetworkBlocked(): Boolean = mustAsk(LOCAL_NETWORK) && !granted(LOCAL_NETWORK)
