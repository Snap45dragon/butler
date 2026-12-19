package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class RingsTest {
    private val floors = listOf("Ground floor", "First floor", "Second floor", "Third floor")

    @Test
    fun `every door and button rings until turned off`() {
        assertTrue(Rings.rings(emptySet(), "1", "3"))
        assertEquals(listOf(1, 2, 3, 4), Rings.buttons(emptySet(), "2", 4))
        assertEquals("Rings like a call for every visitor", Rings.detail(emptySet(), "2", floors))
    }

    @Test
    fun `a button can be turned off at one door only`() {
        val off = setOf("2:3")
        assertFalse(Rings.rings(off, "2", "3"))
        assertTrue(Rings.rings(off, "1", "3"))
        assertTrue(Rings.rings(off, "2", "1"))
        assertTrue(Rings.rings(off, "2", "")) // no button (older butler): the door decides
        assertEquals("Rings for Ground floor, First floor, Third floor", Rings.detail(off, "2", floors))
        assertEquals("Rings for Third floor", Rings.detail(setOf("2:1", "2:2", "2:3"), "2", floors))
    }

    @Test
    fun `a door turned off rings for no button`() {
        assertFalse(Rings.rings(setOf("2"), "2", "1"))
        assertFalse(Rings.rings(setOf("2"), "2", null))
        assertEquals("Off: visitors only show in History", Rings.detail(setOf("2"), "2", floors))
        assertEquals("Off: visitors only show in History", Rings.detail(setOf("1:1", "1:2"), "1", floors.take(2)))
    }
}
