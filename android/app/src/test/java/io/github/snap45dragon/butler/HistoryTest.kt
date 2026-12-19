package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.time.LocalDate
import java.time.ZoneId

class HistoryTest {
    private val now = "2026-12-19T10:00:00+00:00"

    @Test
    fun `describes calls and unlocks`() {
        assertEquals(Line(Kind.MISSED, "Missed visitor", "Button 4"), line(HistoryEvent("call", now, button = 4, outcome = "missed")))
        assertEquals(
            Line(Kind.ANSWERED, "Answered by Alex", "Button 2"),
            line(HistoryEvent("call", now, button = 2, outcome = "answered", by = "Alex")),
        )
        assertEquals(Line(Kind.UNLOCKED, "Unlocked by Sam", "Front door"), line(HistoryEvent("unlock", now, by = "Sam", ok = true)))
        assertEquals(Kind.UNLOCK_FAILED, line(HistoryEvent("unlock", now, by = "Sam", ok = false)).kind)
        assertEquals(Kind.OTHER, line(HistoryEvent("reboot", now)).kind)
        assertEquals("Basement · Button 1", line(HistoryEvent("call", now, door = "Basement", button = 1, outcome = "missed")).detail)
        assertEquals(
            "Basement · First floor",
            line(HistoryEvent("call", now, door = "Basement", button = 2, buttonName = "First floor", outcome = "missed")).detail,
        )
        assertEquals("Basement", line(HistoryEvent("unlock", now, door = "Basement", by = "Sam", ok = true)).detail)
    }

    @Test
    fun `groups by day`() {
        val today = java.time.OffsetDateTime.parse(now).atZoneSameInstant(ZoneId.systemDefault()).toLocalDate()
        assertEquals("Today", day(now, today))
        assertEquals("Yesterday", day(now, today.plusDays(1)))
        assert(day(now, LocalDate.of(2027, 3, 1)).isNotEmpty())
        assertEquals("", day("not a time"))
    }

    @Test
    fun `describes the last visitor`() {
        assertNull(lastText(null))
        fun idle(last: LastCall) = CallState("idle", since = now, last = last)
        assert(lastText(idle(LastCall(4, "missed", now))).orEmpty().startsWith("Missed visitor · Button 4 · "))
        assert(lastText(idle(LastCall(2, "answered", now, answeredName = "Alex"))).orEmpty().startsWith("Answered by Alex · Button 2"))
        assert(lastText(idle(LastCall(2, "missed", now, buttonName = "First floor"))).orEmpty().startsWith("Missed visitor · First floor · "))
    }
}
