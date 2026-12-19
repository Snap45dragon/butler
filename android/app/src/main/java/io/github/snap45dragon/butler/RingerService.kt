package io.github.snap45dragon.butler

import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaPlayer
import android.media.RingtoneManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.util.Log
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat

private const val TAG = "Butler"
private const val TIMEOUT_MS = 70_000L // the door gives up after about 65 s

data class Alert(val sound: Boolean, val vibrate: Boolean)

/** How to ring for the phone's ringer mode, as a normal call would; [quiet] is Do Not Disturb. */
fun alertFor(ringerMode: Int, quiet: Boolean): Alert = when {
    quiet -> Alert(sound = false, vibrate = false)
    ringerMode == AudioManager.RINGER_MODE_NORMAL -> Alert(sound = true, vibrate = true)
    ringerMode == AudioManager.RINGER_MODE_VIBRATE -> Alert(sound = false, vibrate = true)
    else -> Alert(sound = false, vibrate = false)
}

/**
 * Rings: shows the call notification as a short foreground service and plays the phone's
 * ringtone itself, looping, at ring volume, holding audio focus, until answered, declined,
 * stopped by butler, or after 70 s. Played by the app rather than as the notification's
 * sound, which Android may lower or cut short.
 */
class RingerService : Service() {
    private val handler = Handler(Looper.getMainLooper())
    private var call: String? = null
    private var player: MediaPlayer? = null
    private var vibrator: Vibrator? = null
    private var focus: AudioFocusRequest? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val push = Push.Ring(
            intent?.getStringExtra("call") ?: "",
            intent?.getStringExtra("button").orEmpty(),
            intent?.getStringExtra("door") ?: FIRST_DOOR,
            intent?.getStringExtra("doorName").orEmpty(),
            intent?.getStringExtra("buttonName").orEmpty(),
        )
        val type = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SHORT_SERVICE else 0
        ServiceCompat.startForeground(this, Ringing.RING_ID, Ringing.call(this, push), type)
        current = this
        if (call == null) startAlert() // a repeated ring for the same visitor keeps the same sound going
        call = push.call
        handler.removeCallbacksAndMessages(null)
        handler.postDelayed(::finish, TIMEOUT_MS)
        return START_NOT_STICKY
    }

    override fun onTimeout(startId: Int) = finish() // Android 14's limit for short services (3 min)

    override fun onTimeout(startId: Int, fgsType: Int) = finish()

    override fun onDestroy() {
        stopAlert()
        handler.removeCallbacksAndMessages(null)
        if (current === this) current = null
        super.onDestroy()
    }

    fun finish() {
        stopAlert()
        call = null
        ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun startAlert() {
        val audio = getSystemService(AudioManager::class.java)
        val notifications = getSystemService(NotificationManager::class.java)
        val dnd = notifications.currentInterruptionFilter.let {
            it != NotificationManager.INTERRUPTION_FILTER_ALL && it != NotificationManager.INTERRUPTION_FILTER_UNKNOWN
        }
        val bypass = notifications.getNotificationChannel(Ringing.CALLS)?.canBypassDnd() == true
        val alert = alertFor(audio.ringerMode, quiet = dnd && !bypass)
        val asRingtone = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE)
            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
            .build()
        if (alert.sound) {
            focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT).setAudioAttributes(asRingtone).build()
                .also { audio.requestAudioFocus(it) }
            player = try {
                MediaPlayer().apply {
                    setAudioAttributes(asRingtone)
                    setDataSource(this@RingerService, RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE))
                    isLooping = true
                    prepare()
                    start()
                }
            } catch (e: Exception) {
                Log.e(TAG, "playing the ringtone failed", e)
                null
            }
        }
        if (alert.vibrate) {
            vibrator = (if (Build.VERSION.SDK_INT >= 31) getSystemService(VibratorManager::class.java).defaultVibrator
            else @Suppress("DEPRECATION") getSystemService(Vibrator::class.java))
                .also {
                    @Suppress("DEPRECATION") // the AudioAttributes overload works on every version we support
                    it.vibrate(VibrationEffect.createWaveform(longArrayOf(0, 1000, 1000), 0), asRingtone)
                }
        }
    }

    private fun stopAlert() {
        player?.run { runCatching { stop() }; release() }
        player = null
        vibrator?.cancel()
        vibrator = null
        focus?.let { getSystemService(AudioManager::class.java).abandonAudioFocusRequest(it) }
        focus = null
    }

    companion object {
        private var current: RingerService? = null // touched on the main thread only
        private val main = Handler(Looper.getMainLooper())

        fun start(context: Context, push: Push.Ring) {
            val intent = Intent(context, RingerService::class.java).putExtra("call", push.call)
                .putExtra("button", push.button).putExtra("door", push.door).putExtra("doorName", push.doorName)
                .putExtra("buttonName", push.buttonName)
            try {
                ContextCompat.startForegroundService(context, intent)
            } catch (e: Exception) { // e.g. Android didn't treat the push as high priority
                Log.e(TAG, "couldn't start ringing; showing the call silently", e)
                Ringing.manager(context).notify(Ringing.RING_ID, Ringing.call(context, push))
            }
        }

        /** Stops ringing for [call], or whatever rings if null. */
        fun stop(context: Context, call: String?) = main.post {
            val ringer = current
            if (ringer == null) Ringing.manager(context).cancel(Ringing.RING_ID)
            else if (call == null || ringer.call == call) ringer.finish()
        }
    }
}
