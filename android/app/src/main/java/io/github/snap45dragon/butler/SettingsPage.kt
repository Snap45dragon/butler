package io.github.snap45dragon.butler

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.media.RingtoneManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.annotation.DrawableRes
import androidx.core.content.IntentCompat
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp

@Composable
fun SettingsScreen(screen: Screen, door: Door, pairAgain: () -> Unit) {
    val context = LocalContext.current
    var tone by remember { mutableStateOf(Tone.name(context)) }
    val pickTone = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        if (result.resultCode == Activity.RESULT_OK) {
            Tone.set(context, IntentCompat.getParcelableExtra(result.data ?: return@rememberLauncherForActivityResult, RingtoneManager.EXTRA_RINGTONE_PICKED_URI, Uri::class.java))
            tone = Tone.name(context)
        }
    }
    var renaming by remember { mutableStateOf(false) }
    var unpairing by remember { mutableStateOf(false) }
    val pairing = screen.pairing ?: return
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
        Text("Settings", style = MaterialTheme.typography.headlineMedium, modifier = Modifier.padding(top = 20.dp, bottom = 8.dp))

        Section("This phone") {
            Item(R.drawable.sym_smartphone, "Name", pairing.name, "Others see it as \"Answered by ${pairing.name}\"") { renaming = true }
        }

        Section("Ringing") {
            (screen.ringBlocked ?: screen.ringProblem)?.let {
                Item(R.drawable.sym_error, "Doorbell calls can't ring", null, it, tint = MaterialTheme.colorScheme.error)
                Divider()
            }
            val doors = screen.doorList.ifEmpty { listOf(DoorInfo(FIRST_DOOR, "Front door", false)) }
            doors.forEach { d ->
                val count = d.buttonCount
                val names = (1..count).map(d::buttonName)
                val ringing = Rings.buttons(screen.ringsOff, d.id, count)
                Switch(
                    R.drawable.sym_doorbell,
                    if (doors.size == 1) "Ring this phone" else "Ring for ${d.name}",
                    Rings.detail(screen.ringsOff, d.id, names),
                    ringing.isNotEmpty(),
                ) { on ->
                    door.setRings(d.id, on)
                    // Back on with every button off would still be silent: turn them all on.
                    if (on && Rings.buttons(screen.ringsOff - d.id, d.id, count).isEmpty()) {
                        (1..count).forEach { door.setRings(d.id, true, it) }
                    }
                }
                if (ringing.isNotEmpty() && count > 1) {
                    ButtonChoice(names, ringing) { button, on -> door.setRings(d.id, on, button) }
                }
                Divider()
            }
            Item(R.drawable.sym_volume_up, "Ringtone", tone, "The sound for doorbell calls on this phone") {
                pickTone.launch(Tone.picker(context))
            }
            Divider()
            Item(R.drawable.sym_ring_volume, "Test the ringtone", null, "Rings this phone now; Decline stops it") {
                RingerService.start(context, Push.Ring(Ringing.TEST_CALL, ""))
            }
            Divider()
            Item(R.drawable.sym_notifications, "Notifications", null, "Lock screen and Do Not Disturb") {
                context.open(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName))
            }
            if (Build.VERSION.SDK_INT >= 34) {
                Divider()
                Item(R.drawable.sym_call, "Full-screen calls", null, "Shows the call over the lock screen") {
                    context.open(Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, context.packageUri()))
                }
            }
            Divider()
            Item(R.drawable.sym_battery_full, "Battery", null, "Set to Unrestricted so calls arrive while the phone sleeps") {
                context.open(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, context.packageUri()))
            }
        }

        Section("Server") {
            Item(R.drawable.sym_dns, pairing.host, if (screen.online) "Connected" else "Not connected", null)
            Divider()
            Item(R.drawable.sym_qr_code_scanner, "Pair with another butler", null, "Scan a new pairing code", onClick = pairAgain)
            Divider()
            Item(R.drawable.sym_link_off, "Unpair this phone", null, "Stops ringing and forgets the server", tint = MaterialTheme.colorScheme.error) {
                unpairing = true
            }
        }

        Section("About") {
            val version = runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull()
            Item(R.drawable.sym_info, "Butler for Android", version, "Answers your doorbell and opens the door")
        }
        Spacer(Modifier.height(24.dp))
    }

    if (renaming) Rename(pairing.name, { renaming = false }) { door.rename(it); renaming = false }
    if (unpairing) {
        Confirm(
            "Unpair this phone?", "It stops ringing and you'll need a new pairing code to use it again.", "Unpair",
            { unpairing = false; door.unpair() },
        ) { unpairing = false }
    }
}

@Composable
private fun Section(title: String, content: @Composable () -> Unit) {
    Text(
        title.uppercase(), style = Caption, color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(start = 4.dp, top = 20.dp, bottom = 8.dp),
    )
    Card { Column(Modifier.padding(vertical = 4.dp)) { content() } }
}

@Composable
private fun Divider() = HorizontalDivider(Modifier.padding(start = 56.dp), color = MaterialTheme.colorScheme.outlineVariant)

@Composable
private fun Item(
    @DrawableRes icon: Int,
    title: String,
    value: String?,
    detail: String?,
    tint: Color = MaterialTheme.colorScheme.onSurfaceVariant,
    onClick: (() -> Unit)? = null,
) {
    Row(
        Modifier.fillMaxWidth().then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym(icon, tint = tint, size = 22.dp)
        Spacer(Modifier.width(18.dp))
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge, color = if (tint == MaterialTheme.colorScheme.error && onClick != null) tint else MaterialTheme.colorScheme.onSurface)
            detail?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
        }
        value?.let { Text(it, style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(start = 8.dp)) }
        if (onClick != null) Sym(R.drawable.sym_chevron_right, tint = MaterialTheme.colorScheme.onSurfaceVariant, size = 20.dp)
    }
}

@Composable
private fun Switch(@DrawableRes icon: Int, title: String, detail: String, on: Boolean, set: (Boolean) -> Unit) {
    Row(
        Modifier.fillMaxWidth().toggleable(on, role = Role.Switch, onValueChange = set)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Sym(icon, tint = if (on) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant, size = 22.dp)
        Spacer(Modifier.width(18.dp))
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            Text(detail, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(12.dp))
        androidx.compose.material3.Switch(checked = on, onCheckedChange = null)
    }
}

/** One chip per call button (e.g. a floor): the ones that ring this phone are ticked. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ButtonChoice(names: List<String>, ringing: List<Int>, set: (button: Int, on: Boolean) -> Unit) {
    FlowRow(
        Modifier.fillMaxWidth().padding(start = 56.dp, end = 16.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        names.forEachIndexed { i, name ->
            val b = i + 1
            val on = b in ringing
            FilterChip(
                selected = on,
                onClick = { set(b, !on) },
                label = { Text(name) },
                leadingIcon = if (on) ({ Sym(R.drawable.sym_check, size = 16.dp) }) else null,
                colors = FilterChipDefaults.filterChipColors(
                    selectedContainerColor = MaterialTheme.colorScheme.primary.copy(alpha = 0.14f),
                ),
                modifier = Modifier.semantics { contentDescription = "$name ${if (on) "rings" else "doesn't ring"}" },
            )
        }
    }
}

@Composable
private fun Rename(current: String, dismiss: () -> Unit, save: (String) -> Unit) {
    var name by remember { mutableStateOf(current) }
    AlertDialog(
        onDismissRequest = dismiss,
        title = { Text("This phone's name") },
        text = { OutlinedTextField(name, { name = it.take(40) }, singleLine = true, label = { Text("Name") }) },
        confirmButton = { TextButton(onClick = { save(name) }, enabled = name.isNotBlank()) { Text("Save") } },
        dismissButton = { TextButton(onClick = dismiss) { Text("Cancel") } },
    )
}

fun Context.packageUri(): Uri = Uri.fromParts("package", packageName, null)

/** Opens a settings page, falling back to the app's details where a phone lacks it. */
fun Context.open(intent: Intent) {
    runCatching { startActivity(intent) }.onFailure { startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, packageUri())) }
}
