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
    listOf(Manifest.permission.RECORD_AUDIO, LOCAL_NETWORK).filter { mustAsk(it) && !granted(it) }

/** Whether this phone blocks the app from the home network. */
fun Context.localNetworkBlocked(): Boolean = mustAsk(LOCAL_NETWORK) && !granted(LOCAL_NETWORK)
