package io.github.snap45dragon.butler

import java.time.OffsetDateTime
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/** What the call screen shows for a call state; [handle] is this phone's connection. */
data class View(val text: String, val ringing: Boolean, val talking: Boolean)

fun view(s: CallState?, handle: String?): View {
    val talking = s?.status == "answered" && handle != null && s.answeredBy == handle
    val text = when {
        s == null -> "Connecting to butler…"
        s.status == "ringing" -> "Someone is at the door (button ${s.button})"
        talking -> "Talking"
        s.status == "answered" -> s.answeredName?.let { "Answered by $it" } ?: "Answered on another phone"
        s.last?.outcome == "missed" -> "Missed visitor (button ${s.last.button}) at ${time(s.last.ended)}"
        else -> "No one at the door"
    }
    return View(text, ringing = s?.status == "ringing", talking = talking)
}

/** The lock's progress during a call, or null when there is nothing to say. */
fun lockText(lock: LockState?): String? = when (lock?.status) {
    null -> null
    "connecting" -> "Lock: connecting…"
    "retrying" -> "Lock: can't reach it, retrying…"
    "unlocking" -> "Unlocking…"
    "unlocked" -> "Unlocked"
    else -> "Lock: " + listOfNotNull(lock.lock, lock.door).joinToString(", ") { it.lowercase() }.ifEmpty { "ready" }
}

/** An ISO 8601 time as a short local time, e.g. 15:02. */
fun time(iso: String): String = runCatching {
    OffsetDateTime.parse(iso).atZoneSameInstant(java.time.ZoneId.systemDefault())
        .format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT))
}.getOrDefault(iso)
