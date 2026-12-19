package io.github.snap45dragon.butler

import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/** What the screens show for a call state; [handle] is this phone's connection. */
data class View(val text: String, val ringing: Boolean, val talking: Boolean)

fun view(s: CallState?, handle: String?): View {
    val talking = s?.status == "answered" && handle != null && s.answeredBy == handle
    val text = when {
        s == null -> "Connecting to butler…"
        s.status == "ringing" -> "Someone is at the door"
        talking -> "Talking"
        s.status == "answered" -> s.answeredName?.let { "Answered by $it" } ?: "Answered on another phone"
        else -> "No one at the door"
    }
    return View(text, ringing = s?.status == "ringing", talking = talking)
}

/** Of several doors' calls: this phone's, else a ringing one, else one in progress, else the latest visitor's. */
fun active(calls: Collection<CallState>, handle: String?): CallState? =
    calls.firstOrNull { it.status == "answered" && handle != null && it.answeredBy == handle }
        ?: calls.firstOrNull { it.status == "ringing" }
        ?: calls.firstOrNull { it.status == "answered" }
        ?: calls.maxByOrNull { it.last?.ended.orEmpty() }

/** What people call a button: its name from butler (e.g. "First floor"), else "Button 2". */
fun buttonLabel(button: Any?, name: String?): String = name?.takeIf { it.isNotBlank() } ?: "Button $button"

/** "Basement · First floor": the door and whom the visitor wants; no door with one door. */
fun where(s: CallState): String =
    listOfNotNull(s.doorName, s.button?.let { buttonLabel(it, s.buttonName) }).joinToString(" · ")

/** The last visitor at the door [s] is for, for the home screen; null before the first. */
fun lastText(s: CallState?, doors: Int = 1): String? = s?.last?.let {
    val who = if (it.outcome == "missed") "Missed visitor" else "Answered by ${it.answeredName ?: "a phone"}"
    val at = s.doorName?.takeIf { doors > 1 }?.let { " · $it" }.orEmpty()
    "$who$at · ${buttonLabel(it.button, it.buttonName)} · ${whenText(it.ended)}"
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

enum class Kind { ANSWERED, MISSED, UNLOCKED, UNLOCK_FAILED, OTHER }

data class Line(val kind: Kind, val title: String, val detail: String)

/** One history entry as the history page shows it. */
fun line(e: HistoryEvent): Line {
    val button = listOfNotNull(e.door, buttonLabel(e.button, e.buttonName)).joinToString(" · ")
    return when {
        e.type == "call" && e.outcome == "missed" -> Line(Kind.MISSED, "Missed visitor", button)
        e.type == "call" -> Line(Kind.ANSWERED, "Answered by ${e.by ?: "a phone"}", button)
        e.type == "unlock" && e.ok == false ->
            Line(Kind.UNLOCK_FAILED, "Unlock failed", listOfNotNull(e.door, "tried by ${e.by ?: "a phone"}").joinToString(" · "))
        e.type == "unlock" -> Line(Kind.UNLOCKED, "Unlocked by ${e.by ?: "a phone"}", e.door ?: "Front door")
        else -> Line(Kind.OTHER, e.type, "")
    }
}

private fun local(iso: String) = OffsetDateTime.parse(iso).atZoneSameInstant(ZoneId.systemDefault())

/** An ISO 8601 time as a short local time, e.g. 15:02. */
fun time(iso: String): String = runCatching {
    local(iso).format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT))
}.getOrDefault(iso)

/** The day heading for a history entry: Today, Yesterday, or the date. */
fun day(iso: String, today: LocalDate = LocalDate.now()): String = runCatching {
    val d = local(iso).toLocalDate()
    when (d) {
        today -> "Today"
        today.minusDays(1) -> "Yesterday"
        else -> d.format(DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM))
    }
}.getOrDefault("")

/** "15:02" today, else "Yesterday, 15:02" or "14 Dec 2026, 15:02". */
fun whenText(iso: String): String = day(iso).let { if (it == "Today" || it.isEmpty()) time(iso) else "$it, ${time(iso)}" }
