package io.github.snap45dragon.butler

import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp

@Composable
fun HomeScreen(screen: Screen, door: Door, openCall: () -> Unit, openHistory: () -> Unit, fixRinging: () -> Unit) {
    val context = LocalContext.current
    val v = screen.view
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Header(screen)
        StatusCard(screen, openCall) { door.answer() }
        if (screen.networkBlocked) {
            Banner("Butler can't reach your server. Allow Nearby devices.", "Fix") {
                context.startActivity(
                    Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null)),
                )
            }
        }
        screen.ringBlocked?.let { Banner(it, "Fix", fixRinging) }
        screen.ringProblem?.let { Banner(it) }

        Locks(screen, door)
        if (screen.note.isNotEmpty() && !v.ringing) {
            Text(screen.note, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.error)
        }
        Recent(screen.history, openHistory)
        Spacer(Modifier.height(8.dp))
    }
}

@Composable
private fun Header(screen: Screen) {
    Row(Modifier.fillMaxWidth().padding(top = 20.dp, bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text("Butler", style = MaterialTheme.typography.headlineMedium)
            Text(screen.pairing?.name.orEmpty(), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        val (dot, label) = if (screen.online) Brand.Answer to "Connected" else Brand.Muted to "Connecting…"
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.size(8.dp).clip(CircleShape).background(dot))
            Spacer(Modifier.width(6.dp))
            Text(label, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
private fun StatusCard(screen: Screen, openCall: () -> Unit, answer: () -> Unit) {
    val v = screen.view
    val accent = when {
        v.ringing -> Brand.Answer
        v.talking -> Brand.Answer
        screen.call?.status == "answered" -> MaterialTheme.colorScheme.secondary
        else -> MaterialTheme.colorScheme.primary
    }
    Card(Modifier.clickable(enabled = v.ringing || v.talking, onClick = openCall)) {
        Column(Modifier.padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Badge(if (v.ringing || v.talking) R.drawable.sym_doorbell else R.drawable.sym_door_front, accent, 48.dp)
                Spacer(Modifier.width(14.dp))
                Column(Modifier.weight(1f)) {
                    Text(v.text, style = MaterialTheme.typography.titleLarge)
                    val sub = when {
                        v.ringing -> screen.call?.let { where(it, it.button) }
                        v.talking -> screen.call?.doorName?.let { "$it · on this phone" } ?: "On this phone"
                        else -> lastText(screen.call, screen.doorList.size)?.let { "Last: $it" }
                    }
                    sub?.let { Text(it, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant) }
                }
            }
            if (v.ringing) {
                Button(
                    onClick = { answer(); openCall() },
                    modifier = Modifier.fillMaxWidth().height(52.dp),
                    colors = ButtonDefaults.buttonColors(containerColor = Brand.Answer, contentColor = Color.White),
                ) {
                    Sym(R.drawable.sym_call, tint = Color.White, size = 20.dp)
                    Spacer(Modifier.width(8.dp))
                    Text("Answer")
                }
            } else if (v.talking) {
                Button(onClick = openCall, modifier = Modifier.fillMaxWidth().height(52.dp)) { Text("Return to call") }
            }
        }
    }
}

@Composable
private fun Recent(history: List<HistoryEvent>?, openHistory: () -> Unit) {
    if (history.isNullOrEmpty()) return
    Card {
        Column(Modifier.padding(vertical = 8.dp)) {
            Row(Modifier.fillMaxWidth().padding(start = 20.dp, end = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                Text("RECENT", style = Caption, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.weight(1f))
                TextButton(onClick = openHistory) { Text("See all") }
            }
            history.take(3).forEachIndexed { i, e ->
                if (i > 0) HorizontalDivider(Modifier.padding(start = 72.dp), color = MaterialTheme.colorScheme.outlineVariant)
                HistoryRow(e, showDay = true)
            }
        }
    }
}

/** A tap-to-unlock button for each door with a lock: one large, or several side by side. */
@Composable
private fun Locks(screen: Screen, door: Door) {
    val doors = screen.doorList
    val withLocks = doors.filter { it.unlock }
    Card {
        Column(Modifier.padding(vertical = 28.dp).fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
            if (withLocks.size <= 1) {
                val d = withLocks.firstOrNull() ?: doors.firstOrNull()
                TapToUnlock(screen.unlock(d?.id.orEmpty()), enabled = withLocks.isNotEmpty() && screen.online) {
                    d?.let { door.unlock(it.id) }
                }
                Spacer(Modifier.height(8.dp))
                val detail = when {
                    !screen.online -> "Waiting for butler…"
                    withLocks.isEmpty() && screen.handle != null -> "No lock is set up on butler"
                    else -> screen.calls[d?.id]?.lock?.let(::lockText) ?: d?.name ?: "Front door"
                }
                Text(detail, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            } else {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly) {
                    withLocks.forEach { d ->
                        Column(horizontalAlignment = Alignment.CenterHorizontally) {
                            TapToUnlock(screen.unlock(d.id), enabled = screen.online, size = 128.dp) { door.unlock(d.id) }
                            Spacer(Modifier.height(4.dp))
                            Text(
                                screen.calls[d.id]?.lock?.let(::lockText) ?: d.name,
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    }
                }
                if (!screen.online) {
                    Spacer(Modifier.height(8.dp))
                    Text("Waiting for butler…", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
    }
}
