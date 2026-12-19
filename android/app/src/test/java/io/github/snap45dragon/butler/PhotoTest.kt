package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Test

class PhotoTest {
    private fun call(door: String, callId: String) = CallState("ringing", door, since = "", callId = callId)

    @Test
    fun `a photo belongs only to the visit it was taken for`() {
        assertEquals(true, isVisit(call("2", "c1"), "2", "c1"))
        assertEquals(false, isVisit(call("2", "c2"), "2", "c1")) // the next visitor
        assertEquals(false, isVisit(call("1", "c1"), "2", "c1")) // another door
        assertEquals(false, isVisit(null, "2", "c1"))
    }
}
