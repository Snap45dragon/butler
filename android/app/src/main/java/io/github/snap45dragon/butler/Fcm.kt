package io.github.snap45dragon.butler

import android.content.Context
import android.util.Log
import com.google.firebase.FirebaseApp
import com.google.firebase.FirebaseOptions
import com.google.firebase.messaging.FirebaseMessaging
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

private const val TAG = "Butler"

/** Firebase Cloud Messaging: how butler wakes this phone to ring. */
object Fcm {
    /** False when the app was built without google-services.json (docs/deploy.md). */
    val built = BuildConfig.FIREBASE_APP_ID.isNotEmpty()

    fun start(context: Context) {
        if (!built || FirebaseApp.getApps(context).isNotEmpty()) return
        val options = FirebaseOptions.Builder()
            .setProjectId(BuildConfig.FIREBASE_PROJECT_ID)
            .setGcmSenderId(BuildConfig.FIREBASE_SENDER_ID)
            .setApplicationId(BuildConfig.FIREBASE_APP_ID)
            .setApiKey(BuildConfig.FIREBASE_API_KEY)
            .build()
        FirebaseApp.initializeApp(context, options)
    }

    private suspend fun token(): String = suspendCancellableCoroutine { cont ->
        FirebaseMessaging.getInstance().token.addOnCompleteListener { task ->
            val token = task.result.takeIf { task.isSuccessful }
            if (token != null) cont.resume(token) else cont.resumeWithException(task.exception ?: IllegalStateException("no push token"))
        }
    }

    /** Tells butler where to ring this phone; returns a problem to show, or null. */
    suspend fun register(pairing: Pairing, token: String? = null): String? {
        if (!built) return "Ringing is off: this app was built without Firebase settings."
        return try {
            Api(pairing).registerPhone(token ?: token(), pairing.name)
            null
        } catch (e: ApiError) {
            if (e.status == 404) "Ringing is off: butler has no Firebase key (BUTLER_FCM_ACCOUNT)." else "Couldn't turn ringing on: ${e.message}"
        } catch (e: Exception) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            Log.w(TAG, "registering for ringing failed", e)
            "Couldn't turn ringing on: $e"
        }
    }

    /** Best effort: butler also forgets phones Firebase reports as gone. */
    suspend fun unregister(pairing: Pairing) {
        if (!built) return
        runCatching { Api(pairing).removePhone(token()) }.onFailure { Log.w(TAG, "unregistering failed", it) }
    }
}

class PushService : FirebaseMessagingService() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    override fun onMessageReceived(message: RemoteMessage) {
        Push.parse(message.data)?.let { Ringing.handle(this, it) }
    }

    override fun onNewToken(token: String) {
        val pairing = Pairing.load(this) ?: return
        scope.launch { Fcm.register(pairing, token)?.let { Log.w(TAG, it) } }
    }
}
