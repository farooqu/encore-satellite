package com.encore.satellite

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import java.net.URI

internal data class HomeAssistantServer(val name: String, val origin: String)

@Suppress("DEPRECATION") // The serial DNS-SD resolve API also works on API 26.
internal class HomeAssistantDiscovery(context: Context,
    private val report: (servers: List<HomeAssistantServer>, searching: Boolean) -> Unit) {
    private val main = Handler(Looper.getMainLooper())
    private val nsd = context.getSystemService(NsdManager::class.java)
    private val wifi = context.applicationContext.getSystemService(WifiManager::class.java)
    private var lock: WifiManager.MulticastLock? = null
    private var listener: NsdManager.DiscoveryListener? = null
    private val pending = linkedMapOf<String, NsdServiceInfo>()
    private val servers = linkedMapOf<String, HomeAssistantServer>()
    private var resolving = false
    private val timeout = Runnable { finish() }

    fun start() {
        if (listener != null) return
        val browse = object : NsdManager.DiscoveryListener {
            override fun onDiscoveryStarted(type: String) {}
            override fun onDiscoveryStopped(type: String) = whileCurrent(this) { finish() }
            override fun onStartDiscoveryFailed(type: String, code: Int) = whileCurrent(this) { finish() }
            override fun onStopDiscoveryFailed(type: String, code: Int) {}
            override fun onServiceFound(info: NsdServiceInfo) = whileCurrent(this) {
                if (info.serviceName !in servers && info.serviceName !in pending && servers.size + pending.size < 16) {
                    pending[info.serviceName] = info
                    resolveNext()
                }
            }
            override fun onServiceLost(info: NsdServiceInfo) = whileCurrent(this) {
                pending.remove(info.serviceName)
                if (servers.remove(info.serviceName) != null) publish(searching = true)
            }
        }
        listener = browse
        publish(searching = true)
        try {
            lock = wifi?.createMulticastLock("encore-home-assistant")?.also { it.acquire() }
            requireNotNull(nsd).discoverServices("_home-assistant._tcp.", NsdManager.PROTOCOL_DNS_SD, browse)
            main.postDelayed(timeout, 5_000)
        } catch (_: Exception) {
            finish()
        }
    }

    fun stop() {
        main.removeCallbacks(timeout)
        val browse = listener
        listener = null
        if (browse != null) runCatching { nsd?.stopServiceDiscovery(browse) }
        lock?.let { if (it.isHeld) it.release() }
        lock = null
        pending.clear()
        servers.clear()
    }

    private fun finish() {
        publish(searching = false)
        stop()
    }

    private fun publish(searching: Boolean) {
        report(servers.values.distinctBy { it.origin }.sortedBy { it.name }, searching)
    }

    private fun whileCurrent(browse: NsdManager.DiscoveryListener, action: () -> Unit) {
        main.post { if (listener === browse) action() }
    }

    private fun resolveNext() {
        val browse = listener ?: return
        if (resolving) return
        val info = pending.values.firstOrNull() ?: return
        resolving = true
        fun finished(resolved: NsdServiceInfo?) {
            main.post {
                resolving = false
                if (listener === browse && pending[info.serviceName] === info) {
                    pending.remove(info.serviceName)
                    resolved?.let(::advertisedHomeAssistantOrigin)?.let { origin ->
                        servers[info.serviceName] = HomeAssistantServer(info.serviceName.take(160), origin)
                        publish(searching = true)
                    }
                }
                resolveNext()
            }
        }
        runCatching {
            requireNotNull(nsd).resolveService(info, object : NsdManager.ResolveListener {
                override fun onResolveFailed(info: NsdServiceInfo, code: Int) = finished(null)
                override fun onServiceResolved(info: NsdServiceInfo) = finished(info)
            })
        }.onFailure { finished(null) }
    }
}

@Suppress("DEPRECATION")
internal fun advertisedHomeAssistantOrigin(info: NsdServiceInfo): String? {
    val urls = listOf("internal_url", "external_url", "base_url").mapNotNull {
        info.attributes[it]?.toString(Charsets.UTF_8)?.takeUnless(String::isBlank)
    }
    // Keep the advertised hostname for TLS. Only use the HTTP SRV fallback if there's no URL.
    if (urls.isNotEmpty()) return urls.firstNotNullOfOrNull(::homeAssistantOrigin)
    if (info.port !in 1..65535) return null
    val addresses = if (Build.VERSION.SDK_INT >= 34) info.hostAddresses else listOfNotNull(info.host)
    val host = addresses.firstOrNull {
        !it.isAnyLocalAddress && !it.isLoopbackAddress && !it.isMulticastAddress &&
            !it.isLinkLocalAddress && '%' !in it.hostAddress.orEmpty()
    } ?: return null
    return homeAssistantOrigin(URI("http", null, host.hostAddress, info.port, null, null, null).toString())
}
