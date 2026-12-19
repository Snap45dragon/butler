package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Test

class ToneTest {
    private val phone = "content://settings/system/ringtone"

    @Test
    fun `picking Default follows the phone's ringtone`() {
        assertEquals(null, storedTone(phone, phone))
        assertEquals(null, storedTone(null, phone))
        assertEquals("content://media/internal/audio/media/42", storedTone("content://media/internal/audio/media/42", phone))
    }
}
