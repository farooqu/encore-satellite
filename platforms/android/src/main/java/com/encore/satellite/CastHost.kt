package com.encore.satellite

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Handler
import android.os.Looper
import android.util.Log
import com.encore.engine.mobile.Runtime
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.net.HttpURLConnection
import java.net.URI
import java.security.MessageDigest

/** Where the Cast Audio Receiver Lab published the device-authentication responses it observed. */
internal object CastAuthorizationSource {
    const val manifest = "https://github.com/Allcrafter1/cast-audio-receiver-bundles/releases/download/2026.09.20/cast-bundle-manifest-2026.09.20.json"
    const val manifestSHA256 = "2a8edc6897c5763c97c25762cf248f3926b6725550d9a736b358ffcf87a62d51"
}

/**
 * CastAuthorizationImport stores the lab's observed responses on this device.
 * The release manifest names the bundle and is trusted only by the hash pinned
 * above; the bundle must then match the size and hash that manifest names.
 * An existing import is used as it is and is never replaced implicitly.
 */
internal class CastAuthorizationImport(private val directory: File, private val manifest: URI = URI(CastAuthorizationSource.manifest),
    manifestSHA256: String = CastAuthorizationSource.manifestSHA256,
    private val fetch: (URI, Int) -> ByteArray = ::download) {
    private val manifestHash = manifestSHA256.lowercase()

    /** The imported bundle, downloading it the first time. */
    fun bundle(): File {
        val file = File(directory, "certs.json")
        if (file.length() > 0) return file
        val declared = fetch(manifest, 16 * 1024)
        check(sha256(declared) == manifestHash) { "Cast authorization manifest changed" }
        val release = JSONObject(declared.toString(Charsets.UTF_8))
        val location = URI(release.getString("url"))
        check(location.scheme == "https" && location.userInfo == null && location.query == null && location.fragment == null) {
            "Cast authorization location is not a stable HTTPS address"
        }
        val size = release.getInt("size")
        val bytes = fetch(location, size).also {
            check(it.size == size && sha256(it) == release.getString("sha256")) { "Cast authorization bundle changed" }
        }
        check(directory.mkdirs() || directory.isDirectory) { "Could not create Cast authorization storage" }
        val partial = File(directory, "certs.json.partial")
        partial.writeBytes(bytes)
        partial.setReadable(false, false)
        partial.setReadable(true, true)
        check(partial.renameTo(file)) { "Could not store Cast authorization" }
        return file
    }

    private fun sha256(bytes: ByteArray) = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
}

/**
 * CastHost supplies the receiver that the Media player setting gates. Its
 * authorization is the lab's imported device-authentication responses: the
 * engine checks every recorded response before serving any, and moves to the
 * next recorded identity as each short-lived certificate expires. Playback is
 * separate: the runtime owns the YouTube Music session and CastAudio decodes it.
 *
 * update and the AuthorizedCastReceiver run on the main thread; importing and
 * checking the bundle runs off it.
 */
internal class CastHost(context: Context, private val engine: Runtime, private val scope: CoroutineScope,
    private val authorized: (AuthorizedCastReceiver?) -> Unit, private val problem: (String) -> Unit) {
    private val nsd = context.getSystemService(NsdManager::class.java)
    private val directory = File(context.noBackupFilesDir, "cast")
    private val main = Handler(Looper.getMainLooper())
    private var registration: NsdManager.RegistrationListener? = null
    private var pending: Job? = null
    private var held: AuthorizedCastReceiver? = null
    private val refresh = Runnable { withdraw(); advertise() }

    fun update(enabled: Boolean) {
        if (!enabled) { pending?.cancel(); pending = null; return }
        if (pending != null || held != null) return
        pending = scope.launch(Dispatchers.IO) {
            val bundle = runCatching { CastAuthorizationImport(directory).bundle() }
            val ready = bundle.fold({ runCatching { engine.prepareCastReceiver(it.path) } }, { Result.failure<File>(it) })
            withContext(Dispatchers.Main) {
                pending = null
                ready.fold({
                    val next = receiver(bundle.getOrThrow())
                    held = next
                    authorized(next)
                }, { denied("Cast authorization is unavailable; check the connection and the date") })
            }
        }
    }

    private fun receiver(bundle: File) = AuthorizedCastReceiver {
        engine.startCastReceiver(bundle.path)
        if (!advertise()) { engine.stopCastReceiver(); error("Cast receiver could not be advertised") }
        AutoCloseable { withdraw(); engine.stopCastReceiver() }
    }

    /** Advertises the receiver under the identity served now; false when authorization ended. */
    private fun advertise(): Boolean {
        val record = runCatching { engine.castReceiverAdvertisement(engine.espHomeFriendlyName()) }.getOrElse {
            denied("Cast authorization has no valid identity for today's date")
            return false
        }
        val listener = object : NsdManager.RegistrationListener {
            override fun onRegistrationFailed(info: NsdServiceInfo, code: Int) {
                main.post { if (registration === this) denied("Cast discovery unavailable ($code)") }
            }
            override fun onUnregistrationFailed(info: NsdServiceInfo, code: Int) {}
            override fun onServiceRegistered(info: NsdServiceInfo) {}
            override fun onServiceUnregistered(info: NsdServiceInfo) {}
        }
        registration = listener
        main.postDelayed(refresh, (record.expires * 1_000 - System.currentTimeMillis() + 2_000).coerceAtLeast(0))
        val registered = runCatching {
            nsd.registerService(NsdServiceInfo().apply {
                serviceName = record.instance
                // Android's comma syntax adds a subtype PTR pointing at this
                // same service instance, rather than a second Cast route.
                serviceType = "_googlecast._tcp,_2DB7CC49"
                setPort(record.port.toInt())
                for (index in 0L until record.attributeCount()) {
                    val attr = record.attribute(index)
                    setAttribute(attr.key, attr.value)
                }
            }, NsdManager.PROTOCOL_DNS_SD, listener)
        }.isSuccess
        if (!registered) withdraw()
        return registered
    }

    private fun withdraw() {
        main.removeCallbacks(refresh)
        registration?.let { listener -> runCatching { nsd.unregisterService(listener) } }
        registration = null
    }

    /** Authorization ended: withdraw the receiver so the gate closes it. */
    private fun denied(message: String) {
        Log.w("EncoreCast", message)
        held = null
        withdraw()
        problem(message)
        authorized(null)
    }
}

/** Downloads at most limit bytes, following only HTTPS redirects. */
private fun download(address: URI, limit: Int): ByteArray {
    var next = address
    var hops = 0
    while (true) {
        val connection = next.toURL().openConnection() as HttpURLConnection
        connection.instanceFollowRedirects = false
        connection.connectTimeout = 10_000
        connection.readTimeout = 30_000
        try {
            val status = connection.responseCode
            if (status in 300..399) {
                check(++hops < 5) { "Cast authorization download redirected too often" }
                val target = URI.create(checkNotNull(connection.getHeaderField("Location")))
                check(target.scheme == "https") { "Cast authorization download left HTTPS" }
                next = next.resolve(target)
                continue
            }
            check(status in 200..299) { "Cast authorization download failed ($status)" }
            return connection.inputStream.use { input ->
                val out = ByteArrayOutputStream()
                val buffer = ByteArray(16 * 1024)
                while (true) {
                    val count = input.read(buffer)
                    if (count < 0) break
                    check(out.size() + count <= limit) { "Cast authorization download is larger than declared" }
                    out.write(buffer, 0, count)
                }
                out.toByteArray()
            }
        } finally {
            connection.disconnect()
        }
    }
}
