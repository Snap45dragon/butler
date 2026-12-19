package io.github.snap45dragon.butler

import android.Manifest
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import android.media.AudioDeviceInfo
import android.media.AudioManager
import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning
import org.webrtc.SurfaceViewRenderer
import org.webrtc.VideoTrack

class MainActivity : ComponentActivity() {
    private val model: CallModel by viewModels()
    private val askPermissions = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        model.stop() // reconnect so the new connection carries the microphone and network access
        checkPermissions()
        model.start()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (savedInstanceState == null) fromRinging(intent)
        checkPermissions()
        missingPermissions().takeIf { it.isNotEmpty() }?.let { askPermissions.launch(it.toTypedArray()) }
        setContent {
            MaterialTheme(colorScheme = darkColorScheme()) {
                Surface(Modifier.fillMaxSize()) {
                    val screen by model.screen.collectAsStateWithLifecycle()
                    if (screen.pairing == null) PairScreen(model::pair) else CallScreen(screen, model)
                    var crash by remember { mutableStateOf(CrashLog.take(this@MainActivity)) }
                    crash?.let { report -> CrashReport(report) { crash = null } }
                }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        val wasBlocked = model.screen.value.networkBlocked
        checkPermissions() // they may have changed in Settings meanwhile
        if (wasBlocked && !model.screen.value.networkBlocked) model.stop()
        model.start()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        fromRinging(intent)
    }

    /** Opened from the ringing notification: show over the lock screen, and maybe answer. */
    private fun fromRinging(intent: Intent?) {
        val action = intent?.action ?: return
        if (action != Ringing.ANSWER && action != Ringing.SHOW) return
        if (Build.VERSION.SDK_INT >= 27) {
            setShowWhenLocked(true)
            setTurnScreenOn(true)
        } else {
            @Suppress("DEPRECATION")
            window.addFlags(WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON)
        }
        if (intent.getStringExtra("call") == Ringing.TEST_CALL) Ringing.stop(this, Ringing.TEST_CALL)
        else if (action == Ringing.ANSWER) model.answerWhenReady()
    }

    private fun checkPermissions() {
        model.micAllowed = granted(Manifest.permission.RECORD_AUDIO)
        model.setNetworkBlocked(localNetworkBlocked())
        model.setRingBlocked(ringBlocked())
    }

    override fun onStop() {
        super.onStop()
        if (!isChangingConfigurations) model.stop()
    }
}

@Composable
private fun PairScreen(pair: (String, String) -> String?) {
    val context = LocalContext.current
    var name by remember { mutableStateOf(Build.MODEL) }
    var link by remember { mutableStateOf("") }
    var error by remember { mutableStateOf("") }
    val tryPair = { l: String -> error = pair(l, name).orEmpty() }

    Column(Modifier.safeDrawingPadding().padding(24.dp), verticalArrangement = Arrangement.spacedBy(16.dp)) {
        Text("Pair with butler", style = MaterialTheme.typography.headlineMedium)
        Text("On the server, run python -m butler.pair and scan the code it prints.")
        OutlinedTextField(name, { name = it.take(40) }, label = { Text("This phone's name") }, singleLine = true)
        Button(onClick = {
            val options = GmsBarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).build()
            GmsBarcodeScanning.getClient(context, options).startScan()
                .addOnSuccessListener { code -> tryPair(code.rawValue.orEmpty()) }
                .addOnFailureListener { e -> error = "The scanner failed: $e" }
                .addOnCanceledListener { error = "Scanning was cancelled." }
        }) { Text("Scan the pairing code") }
        OutlinedTextField(link, { link = it }, label = { Text("Or paste the butler://pair link") }, singleLine = true)
        OutlinedButton(onClick = { tryPair(link) }, enabled = link.isNotBlank()) { Text("Pair") }
        if (error.isNotEmpty()) Text(error, color = MaterialTheme.colorScheme.error)
    }
}

@Composable
private fun CallScreen(screen: Screen, model: CallModel) {
    val v = view(screen.call, screen.handle)
    var confirmUnlock by remember { mutableStateOf(false) }
    var confirmUnpair by remember { mutableStateOf(false) }
    Speaker(on = v.talking)

    Column(
        Modifier.safeDrawingPadding().padding(24.dp).fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(v.text, style = MaterialTheme.typography.headlineSmall)
        val video = screen.video
        if (v.talking && video != null) DoorVideo(video)
        Row(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
            if (v.ringing) {
                Button(
                    onClick = model::answer,
                    enabled = !screen.busy,
                    colors = ButtonDefaults.buttonColors(containerColor = Color(0xFF2E7D32)),
                ) { Text("Answer") }
            }
            if (v.talking) {
                Button(
                    onClick = model::hangup,
                    enabled = !screen.busy,
                    colors = ButtonDefaults.buttonColors(containerColor = Color(0xFFC62828)),
                ) { Text("Hang up") }
            }
            if (screen.canUnlock && screen.call?.status != "idle" && screen.call != null) {
                OutlinedButton(onClick = { confirmUnlock = true }, enabled = !screen.busy) { Text("Unlock") }
            }
        }
        if (screen.networkBlocked) NetworkBlocked()
        screen.ringBlocked?.let { RingBlocked(it) }
        screen.ringProblem?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        lockText(screen.call?.lock)?.let { Text(it) }
        if (screen.note.isNotEmpty()) Text(screen.note)
        val context = LocalContext.current
        TextButton(onClick = { RingerService.start(context, Push.Ring(Ringing.TEST_CALL, "")) }) { Text("Test the ringtone") }
        TextButton(onClick = { confirmUnpair = true }) { Text("Unpair this phone") }
    }

    // Unlocking opens the door, so it asks first.
    if (confirmUnlock) {
        Confirm("Unlock the door?", "Unlock", { confirmUnlock = false; model.unlock() }) { confirmUnlock = false }
    }
    if (confirmUnpair) {
        Confirm("Unpair this phone?", "Unpair", { confirmUnpair = false; model.unpair() }) { confirmUnpair = false }
    }
}

@Composable
private fun Confirm(question: String, yes: String, onYes: () -> Unit, onNo: () -> Unit) = AlertDialog(
    onDismissRequest = onNo,
    title = { Text(question) },
    confirmButton = { TextButton(onClick = onYes) { Text(yes) } },
    dismissButton = { TextButton(onClick = onNo) { Text("Cancel") } },
)

@Composable
private fun DoorVideo(track: VideoTrack) {
    AndroidView(
        factory = { context -> SurfaceViewRenderer(context).apply { init(DoorCall.egl.eglBaseContext, null) } },
        modifier = Modifier.fillMaxWidth().aspectRatio(16f / 9f),
        update = { renderer -> track.addSink(renderer) },
        onRelease = { renderer ->
            track.removeSink(renderer)
            renderer.release()
        },
    )
}

/** Plays the door through the loudspeaker, as a call, while this phone is talking. */
@Composable
private fun Speaker(on: Boolean) {
    val audio = LocalContext.current.getSystemService(Context.AUDIO_SERVICE) as AudioManager
    DisposableEffect(on) {
        if (on) {
            audio.mode = AudioManager.MODE_IN_COMMUNICATION
            if (Build.VERSION.SDK_INT >= 31) {
                audio.availableCommunicationDevices.firstOrNull { it.type == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER }
                    ?.let { audio.setCommunicationDevice(it) }
            } else {
                audio.legacySpeaker(true)
            }
        }
        onDispose {
            if (on) {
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

/** Shows the last crash so it can be shared, e.g. to yourself by message or email. */
@Composable
private fun CrashReport(report: String, close: () -> Unit) {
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

/** Shown while the phone blocks the app from the home network (Nearby devices denied). */
@Composable
private fun NetworkBlocked() {
    val context = LocalContext.current
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(
            "Butler can't reach your server: allow Nearby devices in the app's permissions.",
            color = MaterialTheme.colorScheme.error,
        )
        Button(onClick = {
            context.startActivity(
                Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null)),
            )
        }) { Text("Open app settings") }
    }
}

/** Shown while notifications or full-screen calls are off, with a way to turn them on. */
@Composable
private fun RingBlocked(why: String) {
    val context = LocalContext.current
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(why, color = MaterialTheme.colorScheme.error)
        Button(onClick = {
            val fullScreen = Build.VERSION.SDK_INT >= 34 && "full-screen" in why
            val settings = if (fullScreen) {
                Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, Uri.fromParts("package", context.packageName, null))
            } else {
                Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
            }
            context.startActivity(settings)
        }) { Text("Open settings") }
    }
}
