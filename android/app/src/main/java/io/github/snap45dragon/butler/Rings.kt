package io.github.snap45dragon.butler

import android.content.Context
import androidx.core.content.edit

/**
 * Which doors and buttons ring this phone: all, unless turned off in Settings. Kept on the
 * phone only, as one set: a door's id turns the whole door off, "<door>:<button>" one button.
 */
object Rings {
    private const val FILE = "settings"
    private const val OFF = "rings-off"

    /** Whether [button] at [door] rings with these [off] choices; an unknown button follows the door. */
    fun rings(off: Set<String>, door: String, button: String?): Boolean =
        door !in off && (button.isNullOrEmpty() || "$door:$button" !in off)

    /** The buttons of [door] (1 to [count]) that ring, or none while the whole door is off. */
    fun buttons(off: Set<String>, door: String, count: Int): List<Int> =
        (1..count).filter { rings(off, door, it.toString()) }

    /** What Settings says under a door's switch; [names] are its buttons', e.g. "First floor". */
    fun detail(off: Set<String>, door: String, names: List<String>): String {
        val on = buttons(off, door, names.size)
        return when {
            on.isEmpty() -> "Off: visitors only show in History"
            on.size == names.size -> "Rings like a call for every visitor"
            else -> "Rings for " + on.joinToString(", ") { names[it - 1] }
        }
    }

    fun off(context: Context): Set<String> = prefs(context).getStringSet(OFF, emptySet()).orEmpty()

    fun on(context: Context, door: String, button: String?) = rings(off(context), door, button)

    /** Turns [door] on or off; with [button], only that button. */
    fun set(context: Context, door: String, on: Boolean, button: Int? = null) = prefs(context).edit {
        val key = if (button == null) door else "$door:$button"
        putStringSet(OFF, if (on) off(context) - key else off(context) + key)
    }

    private fun prefs(context: Context) = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
}
