package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import android.media.AudioManager

class RingingTest {
    private val time = "2026-12-19T10:00:00+00:00"

    @Test
    fun `reads butler's messages`() {
        assertEquals(Push.Ring("c1", "2"), Push.parse(mapOf("type" to "ring", "call" to "c1", "button" to "2", "time" to time)))
        assertEquals(Push.Answered("c1", "Alex"), Push.parse(mapOf("type" to "answered", "call" to "c1", "by" to "Alex")))
        assertEquals(Push.Missed("c1", "2", time), Push.parse(mapOf("type" to "missed", "call" to "c1", "button" to "2", "time" to time)))
    }

    @Test
    fun `ignores messages it doesn't know`() {
        assertNull(Push.parse(mapOf("type" to "ring")))
        assertNull(Push.parse(mapOf("type" to "dance", "call" to "c1")))
    }

    @Test
    fun `says what happened once ringing stops`() {
        assertNull(afterText(Push.Ring("c1", "2")))
        assertEquals("Answered by Alex", afterText(Push.Answered("c1", "Alex")))
        assert(afterText(Push.Missed("c1", "2", time)).orEmpty().startsWith("Missed visitor (button 2) at "))
    }

    @Test
    fun `rings as a call would for the ringer mode`() {
        assertEquals(Alert(sound = true, vibrate = true), alertFor(AudioManager.RINGER_MODE_NORMAL, quiet = false))
        assertEquals(Alert(sound = false, vibrate = true), alertFor(AudioManager.RINGER_MODE_VIBRATE, quiet = false))
        assertEquals(Alert(sound = false, vibrate = false), alertFor(AudioManager.RINGER_MODE_SILENT, quiet = false))
        assertEquals(Alert(sound = false, vibrate = false), alertFor(AudioManager.RINGER_MODE_NORMAL, quiet = true))
    }
}
