package io.github.snap45dragon.butler

import android.app.Application
import android.content.Context
import android.os.Build
import java.io.File

/** Keeps the last crash so the app can show it on the next start (no USB log needed). */
class ButlerApp : Application() {
    val door by lazy { Door(this) }

    override fun onCreate() {
        super.onCreate()
        CrashLog.install(this)
        Ringing.setUp(this)
        Fcm.start(this)
    }
}

val Context.door: Door get() = (applicationContext as ButlerApp).door

object CrashLog {
    private fun file(context: Context) = File(context.filesDir, "last-crash.txt")

    fun install(context: Context) {
        val previous = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { thread, e ->
            runCatching { file(context).writeText(report(context, thread.name, e)) }
            previous?.uncaughtException(thread, e)
        }
    }

    /** The saved crash, once; the pairing token is blanked out. */
    fun take(context: Context): String? {
        val f = file(context)
        if (!f.exists()) return null
        val text = f.readText()
        f.delete()
        return redact(text, Pairing.load(context)?.token)
    }

    fun report(context: Context, thread: String, e: Throwable): String {
        val version = runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull()
        return "Butler $version, Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT}), " +
            "${Build.MANUFACTURER} ${Build.MODEL}\nthread: $thread\n\n${e.stackTraceToString()}"
    }

    fun redact(text: String, token: String?): String =
        if (token.isNullOrEmpty()) text else text.replace(token, "<token>")
}
