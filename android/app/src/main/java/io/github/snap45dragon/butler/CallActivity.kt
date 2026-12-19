package io.github.snap45dragon.butler

import android.app.KeyguardManager
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.SystemClock
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.annotation.DrawableRes
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.Role
import androidx.compose.foundation.layout.width
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.scale
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.delay

/**
 * The call: ringing (Answer, Decline), then talking (video, mute, speaker, unlock, hang
 * up). Declared to show over the lock screen; unlocking the door from there asks for the
 * phone's own unlock first, so a locked phone can't open the door.
 */
class CallActivity : ComponentActivity() {
    private val door get() = applicationContext.door

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        if (Build.VERSION.SDK_INT < 27) { // the manifest attributes start at Android 8.1
            @Suppress("DEPRECATION")
            window.addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON)
        }
        if (savedInstanceState == null && !handle(intent)) return
        setContent {
            ButlerTheme(dark = true) {
                val screen by door.screen.collectAsStateWithLifecycle()
                CallScreen(screen, door, ::unlock, ::decline, ::finish)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    /** Acts on the notification's button; false if there is nothing to show. */
    private fun handle(intent: Intent?): Boolean {
        if (intent?.getStringExtra("call") == Ringing.TEST_CALL) {
            Ringing.stop(this, Ringing.TEST_CALL)
            finish()
            return false
        }
        if (intent?.action == Ringing.ANSWER) door.answerWhenReady(intent.getStringExtra("door"))
        return true
    }

    override fun onStart() {
        super.onStart()
        door.attach()
    }

    override fun onStop() {
        super.onStop()
        if (!isChangingConfigurations) door.detach()
    }

    private fun decline() {
        Ringing.stop(this, door.screen.value.call?.callId)
        finish()
    }

    /** Unlocks the door this call is from. */
    private fun unlock() {
        val at = door.screen.value.call?.door ?: return
        val keyguard = getSystemService(KeyguardManager::class.java)
        if (!keyguard.isKeyguardLocked) return door.unlock(at)
        keyguard.requestDismissKeyguard(this, object : KeyguardManager.KeyguardDismissCallback() {
            override fun onDismissSucceeded() = door.unlock(at)
        })
    }
}

@Composable
private fun CallScreen(screen: Screen, door: Door, unlock: () -> Unit, decline: () -> Unit, close: () -> Unit) {
    val v = screen.view
    var seen by remember { mutableStateOf(false) } // rang or talked while this screen was open
    if (v.ringing || v.talking) seen = true
    val over = screen.call != null && !v.ringing && !v.talking
    LaunchedEffect(over, seen) {
        if (over) {
            delay(if (seen) 2_500 else 6_000)
            close()
        }
    }
    Speaker(v.talking, screen.loud)

    val at = screen.call?.door.orEmpty()
    val unlocked = screen.unlock(at) == Unlock.DONE
    Column(
        Modifier.fillMaxSize().background(Brush.background).safeDrawingPadding().padding(vertical = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text((screen.call?.doorName ?: "Front door").uppercase(), style = Caption, color = Brand.Muted)
        Spacer(Modifier.height(6.dp))
        Text(
            when {
                v.ringing -> "Someone is at the door"
                v.talking -> "Talking"
                unlocked -> "Door unlocked"
                over && screen.call?.last?.outcome == "missed" -> "Visitor left"
                else -> v.text
            },
            style = MaterialTheme.typography.headlineSmall, color = Color.White, textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(4.dp))
        val sub = when {
            v.talking -> screen.talkingSince?.let { elapsed(it) }
            else -> screen.call?.let { c -> (c.button ?: c.last?.button)?.let { "Button $it" } }
        }
        Text(sub ?: " ", style = MaterialTheme.typography.bodyLarge, color = Brand.Muted)

        // The video runs edge to edge: the visitor matters more than margins.
        Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
            val video = screen.video
            if (v.talking && video != null) {
                DoorVideo(video, Modifier.fillMaxWidth().aspectRatio(16f / 9f))
            } else {
                Pulse(active = v.ringing)
            }
        }

        lockText(screen.call?.lock)?.let { Text(it, color = Brand.Muted, style = MaterialTheme.typography.bodyMedium) }
        if (screen.note.isNotEmpty()) {
            Text(
                screen.note, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodyMedium,
                textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = 24.dp),
            )
        }
        Spacer(Modifier.height(16.dp))

        val buttons = Modifier.fillMaxWidth().padding(horizontal = 16.dp)
        when {
            v.ringing -> Row(buttons, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Pill(R.drawable.sym_call_end, "Decline", Brand.Decline, Modifier.weight(1f), onClick = decline)
                Pill(R.drawable.sym_call, "Answer", Brand.Answer, Modifier.weight(1f), enabled = !screen.busy) {
                    door.answer(screen.call?.door)
                }
            }
            v.talking -> Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly) {
                    Toggle(if (screen.muted) R.drawable.sym_mic_off else R.drawable.sym_mic, if (screen.muted) "Unmute" else "Mute", screen.muted) {
                        door.mute(!screen.muted)
                    }
                    Toggle(R.drawable.sym_volume_up, if (screen.loud) "Speaker" else "Earpiece", screen.loud) { door.loud(!screen.loud) }
                }
                Spacer(Modifier.height(20.dp))
                Row(buttons, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    if (screen.doorList.any { it.id == at && it.unlock }) {
                        val state = screen.unlock(at)
                        val (color, label, icon) = unlockLook(state, enabled = true)
                        Pill(
                            icon, if (state == Unlock.IDLE) "Unlock" else label,
                            if (state == Unlock.IDLE) Brand.Brass else color, Modifier.weight(1f),
                            enabled = state != Unlock.WORKING, working = state == Unlock.WORKING,
                            onClick = unlock,
                        )
                    }
                    Pill(R.drawable.sym_call_end, "End call", Brand.Decline, Modifier.weight(1f), enabled = !screen.busy, onClick = door::hangup)
                }
            }
            else -> TextButton(onClick = close) { Text("Close", color = Color.White) }
        }
    }
}

/** A big, easy-to-hit action button: Answer, Decline, Unlock, End call. */
@Composable
private fun Pill(
    @DrawableRes icon: Int,
    label: String,
    color: Color,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    working: Boolean = false,
    onClick: () -> Unit,
) {
    Row(
        modifier.height(84.dp).clip(RoundedCornerShape(28.dp))
            .background(if (enabled || working) color else color.copy(alpha = 0.4f))
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (working) CircularProgressIndicator(Modifier.size(28.dp), color = Color.White, strokeWidth = 3.dp)
        else Sym(icon, tint = if (color == Brand.Brass) Brand.Night else Color.White, size = 30.dp)
        Spacer(Modifier.width(10.dp))
        Text(label, color = if (color == Brand.Brass) Brand.Night else Color.White, style = MaterialTheme.typography.titleLarge)
    }
}

private object Brush {
    val background = Color(0xFF07090D)
}

@Composable
private fun elapsed(since: Long): String {
    var now by remember { mutableLongStateOf(SystemClock.elapsedRealtime()) }
    LaunchedEffect(since) {
        while (true) {
            now = SystemClock.elapsedRealtime()
            delay(1_000)
        }
    }
    val s = ((now - since) / 1000).coerceAtLeast(0)
    return "%d:%02d".format(s / 60, s % 60)
}

/** The doorbell icon, pulsing while it rings. */
@Composable
private fun Pulse(active: Boolean) {
    val pulse = rememberInfiniteTransition(label = "ring")
    val scale by pulse.animateFloat(1f, if (active) 1.25f else 1f, infiniteRepeatable(tween(900), RepeatMode.Reverse), label = "scale")
    Box(contentAlignment = Alignment.Center) {
        Box(Modifier.size(160.dp).scale(scale).clip(CircleShape).background(Brand.Brass.copy(alpha = if (active) 0.14f else 0.06f)))
        Box(Modifier.size(112.dp).clip(CircleShape).background(Brand.Brass.copy(alpha = 0.18f)), contentAlignment = Alignment.Center) {
            Sym(R.drawable.sym_doorbell, tint = Brand.Brass, size = 52.dp)
        }
    }
}

@Composable
private fun Round(@DrawableRes icon: Int, label: String, color: Color, size: Dp, enabled: Boolean = true, onClick: () -> Unit) {
    Column(horizontalAlignment = Alignment.CenterHorizontally) {
        Box(
            Modifier.size(size).clip(CircleShape).background(if (enabled) color else color.copy(alpha = 0.4f))
                .clickable(enabled = enabled, onClickLabel = label, onClick = onClick),
            contentAlignment = Alignment.Center,
        ) { Sym(icon, tint = Color.White, size = size * 0.42f) }
        Spacer(Modifier.height(8.dp))
        Text(label, color = Color.White, style = MaterialTheme.typography.labelLarge)
    }
}

@Composable
private fun Toggle(@DrawableRes icon: Int, label: String, on: Boolean, onClick: () -> Unit) {
    Column(horizontalAlignment = Alignment.CenterHorizontally) {
        Box(
            Modifier.size(64.dp).clip(CircleShape).background(if (on) Color.White else Color.White.copy(alpha = 0.12f))
                .clickable(onClickLabel = label, onClick = onClick),
            contentAlignment = Alignment.Center,
        ) { Sym(icon, tint = if (on) Brand.Night else Color.White, size = 28.dp) }
        Spacer(Modifier.height(8.dp))
        Text(label, color = Color.White, style = MaterialTheme.typography.labelMedium)
    }
}
