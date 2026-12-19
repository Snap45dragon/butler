package io.github.snap45dragon.butler

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.app.NotificationCompat
import androidx.core.app.Person

/** butler's push messages (docs/app-protocol.md, "Ringing"). */
sealed interface Push {
    val call: String
    val door: String
    val doorName: String // empty from butlers before multi-door
    val button: String // empty in answered messages from older butlers

    data class Ring(
        override val call: String,
        override val button: String,
        override val door: String = FIRST_DOOR,
        override val doorName: String = "",
        val buttonName: String = "", // e.g. "First floor"; empty from older butlers
    ) : Push

    data class Answered(
        override val call: String,
        val by: String,
        override val door: String = FIRST_DOOR,
        override val doorName: String = "",
        override val button: String = "",
    ) : Push

    data class Missed(
        override val call: String,
        override val button: String,
        val time: String,
        override val door: String = FIRST_DOOR,
        override val doorName: String = "",
        val buttonName: String = "",
    ) : Push

    companion object {
        fun parse(data: Map<String, String>): Push? {
            val call = data["call"] ?: return null
            val door = data["door"] ?: FIRST_DOOR
            val name = data["doorName"].orEmpty()
            return when (data["type"]) {
                "ring" -> Ring(call, data["button"].orEmpty(), door, name, data["buttonName"].orEmpty())
                "answered" -> Answered(call, data["by"] ?: "another phone", door, name, data["button"].orEmpty())
                "missed" -> Missed(call, data["button"].orEmpty(), data["time"].orEmpty(), door, name, data["buttonName"].orEmpty())
                else -> null
            }
        }
    }
}

/** "Basement · First floor", or "First floor" from a butler with one door. */
fun ringText(push: Push.Ring): String =
    if (push.call == Ringing.TEST_CALL) "Test ring: Decline to stop"
    else listOf(push.doorName, buttonLabel(push.button, push.buttonName)).filter { it.isNotEmpty() }.joinToString(" · ")

/** What the quiet follow-up notification says once a call stops ringing. */
fun afterText(push: Push): String? {
    val at = if (push.doorName.isEmpty()) "" else " at the ${push.doorName}"
    return when (push) {
        is Push.Ring -> null
        is Push.Answered -> "Answered by ${push.by}$at"
        is Push.Missed -> "Missed visitor$at (${buttonLabel(push.button, push.buttonName)}) at ${time(push.time)}"
    }
}

/**
 * The ringing notifications: a call-style notification with Answer and Decline and a
 * full-screen call screen when locked. It is silent; [RingerService] plays the ringtone,
 * so its volume doesn't depend on how Android treats notification sounds.
 */
object Ringing {
    const val ANSWER = "io.github.snap45dragon.butler.ANSWER"
    const val SHOW = "io.github.snap45dragon.butler.SHOW_CALL"
    const val RING_ID = 1
    const val TEST_CALL = "test" // butler's call ids are never this
    private const val OLD_CALLS = "doorbell-calls" // 0.2.0's channel, which played the sound itself
    const val CALLS = "doorbell-ringing"
    private const val UPDATES = "doorbell-updates"
    private const val INFO_ID = 2

    fun setUp(context: Context) {
        val calls = NotificationChannel(CALLS, "Doorbell calls", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Shows the doorbell call; the app plays the ringtone"
            setSound(null, null)
            enableVibration(false)
        }
        val updates = NotificationChannel(UPDATES, "Doorbell updates", NotificationManager.IMPORTANCE_LOW).apply {
            description = "Who answered, and missed visitors"
        }
        manager(context).deleteNotificationChannel(OLD_CALLS)
        manager(context).createNotificationChannels(listOf(calls, updates))
    }

    fun handle(context: Context, push: Push) {
        if (!Rings.on(context, push.door, push.button)) return // this phone turned that door or button off
        when (push) {
            is Push.Ring -> RingerService.start(context, push)
            else -> stop(context, push.call, afterText(push))
        }
    }

    /** Stops ringing for [call] (any call if null); with [text], leaves a quiet note behind. */
    fun stop(context: Context, call: String?, text: String? = null) {
        RingerService.stop(context, call)
        if (text != null) {
            val note = NotificationCompat.Builder(context, UPDATES)
                .setSmallIcon(R.drawable.ic_bell)
                .setContentTitle("Doorbell")
                .setContentText(text)
                .setContentIntent(
                    PendingIntent.getActivity(
                        context, 0, Intent(context, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE,
                    ),
                )
                .setAutoCancel(true)
                .build()
            manager(context).notify(INFO_ID, note)
        }
    }

    fun call(context: Context, push: Push.Ring): Notification {
        val caller = Person.Builder().setName(push.doorName.ifEmpty { "Doorbell" }).setImportant(true).build()
        val decline = PendingIntent.getBroadcast(
            context, 0,
            Intent(context, DeclineReceiver::class.java).putExtra("call", push.call),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        manager(context).cancel(INFO_ID)
        return NotificationCompat.Builder(context, CALLS)
            .setSmallIcon(R.drawable.ic_bell)
            .setContentTitle("Someone is at the door")
            .setContentText(ringText(push))
            .setStyle(NotificationCompat.CallStyle.forIncomingCall(caller, decline, activity(context, ANSWER, push)))
            .setCategory(NotificationCompat.CATEGORY_CALL)
            .setPriority(NotificationCompat.PRIORITY_MAX)
            .setFullScreenIntent(activity(context, SHOW, push), true)
            .setContentIntent(activity(context, SHOW, push))
            .setOngoing(true)
            .build()
    }

    private fun activity(context: Context, action: String, push: Push.Ring): PendingIntent = PendingIntent.getActivity(
        context, action.hashCode(),
        Intent(context, CallActivity::class.java).setAction(action).putExtra("call", push.call).putExtra("door", push.door)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )

    fun manager(context: Context): NotificationManager = context.getSystemService(NotificationManager::class.java)
}

/** Decline silences this phone only; the others keep ringing. */
class DeclineReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) = Ringing.stop(context, intent.getStringExtra("call"))
}
