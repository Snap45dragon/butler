package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class StatusTest {
    private val since = "2026-12-19T10:00:00+00:00"

    @Test
    fun `describes each call state`() {
        val ringing = CallState("ringing", since, callId = "c", button = 2)
        val answered = ringing.copy(status = "answered", answeredBy = "me")
        val missed = CallState("idle", since, last = LastCall(1, "missed", since))
        assertEquals(View("Connecting to butler…", ringing = false, talking = false), view(null, null))
        assertEquals(View("Someone is at the door (button 2)", ringing = true, talking = false), view(ringing, "me"))
        assertEquals(View("Talking", ringing = false, talking = true), view(answered, "me"))
        assertEquals("Answered on another phone", view(answered, "other").text)
        assertEquals("Answered on another phone", view(answered, null).text)
        assertEquals("Answered by Alex", view(answered.copy(answeredName = "Alex"), "other").text)
        assert(view(missed, "me").text.startsWith("Missed visitor (button 1) at "))
        assertEquals("No one at the door", view(CallState("idle", since), "me").text)
    }

    @Test
    fun `describes the lock`() {
        assertNull(lockText(null))
        assertEquals("Unlocking…", lockText(LockState("unlocking")))
        assertEquals("Lock: locked, closed", lockText(LockState("connected", "LOCKED", "CLOSED")))
        assertEquals("Lock: ready", lockText(LockState("connected")))
    }
}
