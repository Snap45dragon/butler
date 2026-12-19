package io.github.snap45dragon.butler

import android.content.Context
import android.content.Intent
import android.media.RingtoneManager
import android.net.Uri
import android.provider.Settings
import androidx.core.content.edit
import androidx.core.net.toUri

/**
 * The sound a doorbell call plays: the phone's own ringtone unless this phone picked
 * another in Butler's Settings. The app plays it itself (RingerService), so the system's
 * notification sound settings don't change it.
 */
object Tone {
    private const val FILE = "settings"
    private const val KEY = "ringtone"

    /** The sound to play: the picked one, or the phone's ringtone. */
    fun uri(context: Context): Uri = prefs(context).getString(KEY, null)?.toUri() ?: Settings.System.DEFAULT_RINGTONE_URI

    /** Keeps the system picker's choice; "Default" (or nothing) means the phone's ringtone. */
    fun set(context: Context, picked: Uri?) = prefs(context).edit {
        val keep = storedTone(picked?.toString(), Settings.System.DEFAULT_RINGTONE_URI.toString())
        if (keep == null) remove(KEY) else putString(KEY, keep)
    }

    /** What Settings shows, e.g. "Phone ringtone" or the sound's title. */
    fun name(context: Context): String {
        val picked = prefs(context).getString(KEY, null) ?: return "Phone ringtone"
        return runCatching { RingtoneManager.getRingtone(context, picked.toUri())?.getTitle(context) }.getOrNull() ?: "Custom"
    }

    /** The system's sound picker, opened on the current choice. */
    fun picker(context: Context): Intent = Intent(RingtoneManager.ACTION_RINGTONE_PICKER)
        .putExtra(RingtoneManager.EXTRA_RINGTONE_TYPE, RingtoneManager.TYPE_RINGTONE)
        .putExtra(RingtoneManager.EXTRA_RINGTONE_TITLE, "Doorbell ringtone")
        .putExtra(RingtoneManager.EXTRA_RINGTONE_SHOW_DEFAULT, true)
        .putExtra(RingtoneManager.EXTRA_RINGTONE_DEFAULT_URI, Settings.System.DEFAULT_RINGTONE_URI)
        .putExtra(RingtoneManager.EXTRA_RINGTONE_SHOW_SILENT, false)
        .putExtra(RingtoneManager.EXTRA_RINGTONE_EXISTING_URI, uri(context))

    private fun prefs(context: Context) = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
}

/** What to store for a picked sound: nothing when it is the phone's ringtone ([phoneDefault]). */
fun storedTone(picked: String?, phoneDefault: String): String? = picked?.takeIf { it != phoneDefault }
