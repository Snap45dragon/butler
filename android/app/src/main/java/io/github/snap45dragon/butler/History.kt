package io.github.snap45dragon.butler

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HistoryScreen(screen: Screen, door: Door) {
    LaunchedEffect(Unit) { door.refreshHistory() }
    val history = screen.history
    PullToRefreshBox(isRefreshing = false, onRefresh = door::refreshHistory, modifier = Modifier.fillMaxSize()) {
        LazyColumn(Modifier.fillMaxSize().padding(horizontal = 20.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            item { Text("History", style = MaterialTheme.typography.headlineMedium, modifier = Modifier.padding(top = 20.dp)) }
            item {
                Text(
                    "Visitors and unlocks from every phone, kept by butler.",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            screen.historyError?.let { item { Banner(it, "Retry", door::refreshHistory) } }
            when {
                history == null && screen.historyError == null -> item {
                    Column(Modifier.fillMaxWidth().padding(48.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        CircularProgressIndicator()
                    }
                }
                history.isNullOrEmpty() -> item {
                    Empty(R.drawable.sym_history, "Nothing yet", "Doorbell calls and unlocks will show up here.")
                }
                else -> history.groupBy { day(it.time) }.forEach { (heading, events) ->
                    item(key = "day-$heading") {
                        Text(heading.uppercase(), style = Caption, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 8.dp, start = 4.dp))
                    }
                    item(key = "card-$heading") {
                        Card {
                            Column(Modifier.padding(vertical = 4.dp)) {
                                events.forEachIndexed { i, e ->
                                    if (i > 0) HorizontalDivider(Modifier.padding(start = 72.dp), color = MaterialTheme.colorScheme.outlineVariant)
                                    HistoryRow(e, showDay = false)
                                }
                            }
                        }
                    }
                }
            }
            item { Spacer(Modifier.padding(bottom = 16.dp)) }
        }
    }
}

@Composable
fun HistoryRow(e: HistoryEvent, showDay: Boolean) {
    val l = line(e)
    val colors = MaterialTheme.colorScheme
    val (icon, tint) = when (l.kind) {
        Kind.ANSWERED -> R.drawable.sym_call to Brand.Answer
        Kind.MISSED -> R.drawable.sym_call_end to Brand.Decline
        Kind.UNLOCKED -> R.drawable.sym_lock_open to colors.primary
        Kind.UNLOCK_FAILED -> R.drawable.sym_error to colors.error
        Kind.OTHER -> R.drawable.sym_info to colors.onSurfaceVariant
    }
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
        Badge(icon, tint)
        Spacer(Modifier.width(16.dp))
        Column(Modifier.weight(1f)) {
            Text(l.title, style = MaterialTheme.typography.bodyLarge)
            if (l.detail.isNotEmpty()) Text(l.detail, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
        Text(if (showDay) whenText(e.time) else time(e.time), style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
    }
}
