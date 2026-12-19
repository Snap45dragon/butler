package io.github.snap45dragon.butler

import android.Manifest
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.NavigationBarItemDefaults
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle

private enum class Tab(val label: String, val icon: Int) {
    HOME("Home", R.drawable.sym_home),
    HISTORY("History", R.drawable.sym_history),
    SETTINGS("Settings", R.drawable.sym_settings),
}

/** The app: pairing on first run, then Home, History and Settings. Calls open [CallActivity]. */
class MainActivity : ComponentActivity() {
    private val door get() = applicationContext.door
    private val askPermissions = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        checkPermissions()
        door.restart() // so the new connection carries the microphone and network access
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        checkPermissions()
        missingPermissions().takeIf { it.isNotEmpty() }?.let { askPermissions.launch(it.toTypedArray()) }
        setContent {
            ButlerTheme {
                val screen by door.screen.collectAsStateWithLifecycle()
                var tab by rememberSaveable { mutableStateOf(Tab.HOME) }
                var pairingAgain by rememberSaveable { mutableStateOf(false) }
                val pairing = screen.pairing
                if (pairing == null || pairingAgain) {
                    BackHandler(pairingAgain) { pairingAgain = false }
                    Scaffold { padding ->
                        Box(Modifier.padding(padding).fillMaxSize()) {
                            PairScreen(
                                pairing?.name,
                                { link, name -> door.pair(link, name).also { if (it == null) pairingAgain = false } },
                                if (pairingAgain) ({ pairingAgain = false }) else null,
                            )
                        }
                    }
                } else {
                    BackHandler(tab != Tab.HOME) { tab = Tab.HOME }
                    Scaffold(bottomBar = { Tabs(tab) { tab = it } }) { padding ->
                        Box(Modifier.padding(padding).fillMaxSize()) {
                            when (tab) {
                                Tab.HOME -> HomeScreen(screen, door, ::openCall, { tab = Tab.HISTORY }, ::fixRinging)
                                Tab.HISTORY -> HistoryScreen(screen, door)
                                Tab.SETTINGS -> SettingsScreen(screen, door) { pairingAgain = true }
                            }
                        }
                    }
                }
                var crash by remember { mutableStateOf(CrashLog.take(this@MainActivity)) }
                crash?.let { report -> CrashReport(report) { crash = null } }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        val wasBlocked = door.screen.value.networkBlocked
        checkPermissions() // they may have changed in Settings meanwhile
        door.attach()
        if (wasBlocked && !door.screen.value.networkBlocked) door.restart()
    }

    override fun onStop() {
        super.onStop()
        if (!isChangingConfigurations) door.detach()
    }

    private fun checkPermissions() {
        door.micAllowed = granted(Manifest.permission.RECORD_AUDIO)
        door.setNetworkBlocked(localNetworkBlocked())
        door.setRingBlocked(ringBlocked())
    }

    private fun openCall() = startActivity(Intent(this, CallActivity::class.java))

    private fun fixRinging() {
        val why = door.screen.value.ringBlocked.orEmpty()
        open(
            if (Build.VERSION.SDK_INT >= 34 && "full-screen" in why) {
                Intent(Settings.ACTION_MANAGE_APP_USE_FULL_SCREEN_INTENT, packageUri())
            } else {
                Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName)
            },
        )
    }
}

@Composable
private fun Tabs(current: Tab, select: (Tab) -> Unit) {
    NavigationBar(containerColor = MaterialTheme.colorScheme.surfaceContainerLow) {
        Tab.entries.forEach { t ->
            val selected = t == current
            NavigationBarItem(
                selected = selected,
                onClick = { select(t) },
                icon = { Sym(t.icon, tint = if (selected) MaterialTheme.colorScheme.onPrimaryContainer else MaterialTheme.colorScheme.onSurfaceVariant) },
                label = { Text(t.label) },
                colors = NavigationBarItemDefaults.colors(indicatorColor = MaterialTheme.colorScheme.primaryContainer),
            )
        }
    }
}
