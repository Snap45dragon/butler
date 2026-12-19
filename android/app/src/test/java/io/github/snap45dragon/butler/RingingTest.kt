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
        assertEquals(
            Push.Answered("c1", "Alex", "2", "Basement", button = "3"),
            Push.parse(mapOf("type" to "answered", "call" to "c1", "by" to "Alex", "door" to "2", "doorName" to "Basement", "button" to "3")),
        )
        assertEquals(Push.Missed("c1", "2", time), Push.parse(mapOf("type" to "missed", "call" to "c1", "button" to "2", "time" to time)))
    }

    @Test
    fun `ignores messages it doesn't know`() {
        assertEquals(
            Push.Ring("c1", "2", "2", "Basement"),
            Push.parse(mapOf("type" to "ring", "call" to "c1", "button" to "2", "door" to "2", "doorName" to "Basement")),
        )
        assertNull(Push.parse(mapOf("type" to "ring")))
        assertNull(Push.parse(mapOf("type" to "dance", "call" to "c1")))
    }

    @Test
    fun `says what happened once ringing stops`() {
        assertNull(afterText(Push.Ring("c1", "2")))
        assertEquals("Answered by Alex", afterText(Push.Answered("c1", "Alex")))
        assert(afterText(Push.Missed("c1", "2", time)).orEmpty().startsWith("Missed visitor (Button 2) at "))
        assert(afterText(Push.Missed("c1", "2", time, "2", "Basement", "First floor")).orEmpty().startsWith("Missed visitor at the Basement (First floor) at "))
        assertEquals("Answered by Alex at the Basement", afterText(Push.Answered("c1", "Alex", "2", "Basement")))
        assertEquals("Basement · Button 2", ringText(Push.Ring("c1", "2", "2", "Basement")))
        assertEquals("Button 2", ringText(Push.Ring("c1", "2")))
        assertEquals("Basement · First floor", ringText(Push.Ring("c1", "2", "2", "Basement", "First floor")))
        assertEquals(
            Push.Ring("c1", "2", "2", "Basement", "First floor"),
            Push.parse(mapOf("type" to "ring", "call" to "c1", "button" to "2", "door" to "2", "doorName" to "Basement", "buttonName" to "First floor")),
        )
    }

    @Test
    fun `rings as a call would for the ringer mode`() {
        assertEquals(Alert(sound = true, vibrate = true), alertFor(AudioManager.RINGER_MODE_NORMAL, quiet = false))
        assertEquals(Alert(sound = false, vibrate = true), alertFor(AudioManager.RINGER_MODE_VIBRATE, quiet = false))
        assertEquals(Alert(sound = false, vibrate = false), alertFor(AudioManager.RINGER_MODE_SILENT, quiet = false))
        assertEquals(Alert(sound = false, vibrate = false), alertFor(AudioManager.RINGER_MODE_NORMAL, quiet = true))
    }
}

class SilenceTest {
    @org.junit.Test
    fun `volume keys silence the ring and other keys don't`() {
        org.junit.Assert.assertEquals(
            listOf(true, true, true, false),
            listOf(
                android.view.KeyEvent.KEYCODE_VOLUME_UP, android.view.KeyEvent.KEYCODE_VOLUME_DOWN,
                android.view.KeyEvent.KEYCODE_VOLUME_MUTE, android.view.KeyEvent.KEYCODE_POWER,
            ).map(::silencesRing),
        )
    }
}
