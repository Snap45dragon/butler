package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class StatusTest {
    private val since = "2026-12-19T10:00:00+00:00"

    @Test
    fun `describes each call state`() {
        val ringing = CallState("ringing", since = since, callId = "c", button = 2)
        val answered = ringing.copy(status = "answered", answeredBy = "me")
        val missed = CallState("idle", since = since, last = LastCall(1, "missed", since))
        assertEquals(View("Connecting to butler…", ringing = false, talking = false), view(null, null))
        assertEquals(View("Someone is at the door", ringing = true, talking = false), view(ringing, "me"))
        assertEquals(View("Talking", ringing = false, talking = true), view(answered, "me"))
        assertEquals("Answered on another phone", view(answered, "other").text)
        assertEquals("Answered on another phone", view(answered, null).text)
        assertEquals("Answered by Alex", view(answered.copy(answeredName = "Alex"), "other").text)
        assertEquals("No one at the door", view(missed, "me").text)
        assertEquals("No one at the door", view(CallState("idle", since = since), "me").text)
    }

    @Test
    fun `picks the call that matters among several doors`() {
        val idle = CallState("idle", door = "1", since = since, last = LastCall(1, "missed", "2026-12-19T09:00:00+00:00"))
        val later = CallState("idle", door = "2", since = since, last = LastCall(3, "missed", "2026-12-19T10:00:00+00:00"))
        val ringing = CallState("ringing", door = "2", since = since, callId = "c", button = 2)
        val mine = CallState("answered", door = "1", since = since, callId = "d", answeredBy = "me")
        assertNull(active(emptyList(), "me"))
        assertEquals(later, active(listOf(idle, later), "me")) // the latest visitor
        assertEquals(ringing, active(listOf(idle, ringing), "me"))
        assertEquals(mine, active(listOf(ringing, mine), "me")) // this phone's call comes first
        assertEquals(ringing, active(listOf(ringing, mine), "other"))
    }

    @Test
    fun `names the door when there are several`() {
        val ringing = CallState("ringing", door = "2", doorName = "Basement", since = since, button = 2)
        assertEquals("Basement · Button 2", where(ringing))
        assertEquals("Button 2", where(ringing.copy(doorName = null)))
        assertEquals("Basement · First floor", where(ringing.copy(buttonName = "First floor")))
        val missed = ringing.copy(status = "idle", last = LastCall(2, "missed", since))
        assert(lastText(missed, doors = 2).orEmpty().startsWith("Missed visitor · Basement · Button 2 · "))
        assert(lastText(missed, doors = 1).orEmpty().startsWith("Missed visitor · Button 2 · "))
    }

    @Test
    fun `describes the lock`() {
        assertNull(lockText(null))
        assertEquals("Unlocking…", lockText(LockState("unlocking")))
        assertEquals("Lock: locked, closed", lockText(LockState("connected", "LOCKED", "CLOSED")))
        assertEquals("Lock: ready", lockText(LockState("connected")))
    }
}
