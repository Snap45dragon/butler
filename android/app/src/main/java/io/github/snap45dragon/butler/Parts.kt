package io.github.snap45dragon.butler

import android.content.Context
import android.content.Intent
import android.media.AudioDeviceInfo
import android.media.AudioManager
import android.os.Build
import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import org.webrtc.SurfaceViewRenderer
import org.webrtc.VideoTrack

@Composable
fun Sym(@DrawableRes icon: Int, modifier: Modifier = Modifier, tint: Color = Color.Unspecified, size: Dp = 24.dp) =
    Icon(
        painterResource(icon), null, modifier.size(size),
        tint = if (tint == Color.Unspecified) MaterialTheme.colorScheme.onSurface else tint,
    )

/** A round icon in a tinted circle, as used in lists. */
@Composable
fun Badge(@DrawableRes icon: Int, tint: Color, size: Dp = 40.dp) {
    Box(Modifier.size(size).clip(CircleShape).background(tint.copy(alpha = 0.16f)), contentAlignment = Alignment.Center) {
        Sym(icon, tint = tint, size = size * 0.5f)
    }
}

@Composable
fun Card(modifier: Modifier = Modifier, content: @Composable () -> Unit) = Surface(
    modifier.fillMaxWidth(),
    shape = RoundedCornerShape(24.dp),
    color = MaterialTheme.colorScheme.surfaceContainer,
    content = content,
)

/** A problem with a way to fix it, e.g. a permission that's off. */
@Composable
fun Banner(text: String, action: String? = null, onAction: () -> Unit = {}) {
    Surface(shape = RoundedCornerShape(16.dp), color = MaterialTheme.colorScheme.errorContainer.copy(alpha = 0.35f)) {
        Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 12.dp, bottom = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Sym(R.drawable.sym_error, tint = MaterialTheme.colorScheme.error, size = 20.dp)
            Spacer(Modifier.width(12.dp))
            Text(text, Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
            if (action != null) TextButton(onClick = onAction) { Text(action) }
        }
    }
}

/** What an unlock button shows for each step: its colour, words and icon. */
@Composable
fun unlockLook(state: Unlock, enabled: Boolean): Triple<Color, String, Int> {
    val colors = MaterialTheme.colorScheme
    return when (state) {
        Unlock.WORKING -> Triple(colors.primary, "Unlocking…", R.drawable.sym_lock_open)
        Unlock.DONE -> Triple(Brand.Answer, "Unlocked", R.drawable.sym_check_circle)
        Unlock.FAILED -> Triple(colors.error, "Didn't unlock", R.drawable.sym_error)
        Unlock.IDLE -> Triple(colors.primary, if (enabled) "Tap to unlock" else "Unlock unavailable", R.drawable.sym_lock)
    }
}

/** A round button that opens the door with one tap, then shows the result. */
@Composable
fun TapToUnlock(state: Unlock, enabled: Boolean, size: Dp = 168.dp, onUnlock: () -> Unit) {
    val haptics = LocalHapticFeedback.current
    val colors = MaterialTheme.colorScheme
    val (ring, label, icon) = unlockLook(state, enabled)
    val tappable = enabled && state != Unlock.WORKING
    Column(horizontalAlignment = Alignment.CenterHorizontally) {
        Box(
            Modifier.size(size).clip(CircleShape)
                .background(if (enabled) ring.copy(alpha = 0.12f) else colors.surfaceContainerHigh)
                .border(2.dp, if (enabled) ring.copy(alpha = 0.35f) else colors.outlineVariant, CircleShape)
                .clickable(enabled = tappable, role = Role.Button, onClickLabel = "Unlock the door") {
                    haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                    onUnlock()
                },
            contentAlignment = Alignment.Center,
        ) {
            if (state == Unlock.WORKING) CircularProgressIndicator(Modifier.size(size), color = ring, strokeWidth = 4.dp)
            Sym(icon, tint = if (enabled) ring else colors.onSurfaceVariant, size = size * 0.3f)
        }
        Spacer(Modifier.padding(top = 12.dp))
        Text(label, style = MaterialTheme.typography.titleMedium, color = if (enabled) colors.onSurface else colors.onSurfaceVariant)
    }
}

@Composable
fun DoorVideo(track: VideoTrack, modifier: Modifier = Modifier) {
    AndroidView(
        factory = { context -> SurfaceViewRenderer(context).apply { init(DoorCall.egl.eglBaseContext, null) } },
        modifier = modifier,
        update = { renderer -> track.addSink(renderer) },
        onRelease = { renderer ->
            track.removeSink(renderer)
            renderer.release()
        },
    )
}

/** Routes the call's audio while this phone talks: loudspeaker or earpiece. */
@Composable
fun Speaker(talking: Boolean, loud: Boolean) {
    val audio = LocalContext.current.getSystemService(Context.AUDIO_SERVICE) as AudioManager
    DisposableEffect(talking, loud) {
        if (talking) {
            audio.mode = AudioManager.MODE_IN_COMMUNICATION
            if (Build.VERSION.SDK_INT >= 31) {
                val type = if (loud) AudioDeviceInfo.TYPE_BUILTIN_SPEAKER else AudioDeviceInfo.TYPE_BUILTIN_EARPIECE
                audio.availableCommunicationDevices.firstOrNull { it.type == type }?.let { audio.setCommunicationDevice(it) }
            } else {
                audio.legacySpeaker(loud)
            }
        }
        onDispose {
            if (talking) {
                if (Build.VERSION.SDK_INT >= 31) audio.clearCommunicationDevice() else audio.legacySpeaker(false)
                audio.mode = AudioManager.MODE_NORMAL
            }
        }
    }
}

@Suppress("DEPRECATION") // the only way before Android 12
private fun AudioManager.legacySpeaker(on: Boolean) {
    isSpeakerphoneOn = on
}

@Composable
fun Confirm(question: String, detail: String?, yes: String, onYes: () -> Unit, onNo: () -> Unit) = AlertDialog(
    onDismissRequest = onNo,
    title = { Text(question) },
    text = detail?.let { { Text(it) } },
    confirmButton = { TextButton(onClick = onYes) { Text(yes) } },
    dismissButton = { TextButton(onClick = onNo) { Text("Cancel") } },
)

/** Shows the last crash so it can be shared, e.g. to yourself by message or email. */
@Composable
fun CrashReport(report: String, close: () -> Unit) {
    val context = LocalContext.current
    AlertDialog(
        onDismissRequest = close,
        title = { Text("Butler crashed last time") },
        text = {
            Text(report, style = MaterialTheme.typography.bodySmall, modifier = Modifier.verticalScroll(rememberScrollState()))
        },
        confirmButton = {
            TextButton(onClick = {
                val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, report)
                context.startActivity(Intent.createChooser(send, "Share the crash report"))
                close()
            }) { Text("Share") }
        },
        dismissButton = { TextButton(onClick = close) { Text("Close") } },
    )
}

@Composable
fun Empty(@DrawableRes icon: Int, title: String, detail: String) {
    Column(Modifier.fillMaxWidth().padding(vertical = 48.dp, horizontal = 24.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Badge(icon, MaterialTheme.colorScheme.onSurfaceVariant, 56.dp)
        Text(title, style = MaterialTheme.typography.titleMedium)
        Text(detail, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center)
    }
}
