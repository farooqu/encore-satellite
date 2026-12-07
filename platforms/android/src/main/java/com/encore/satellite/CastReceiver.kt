package com.encore.satellite

/** Supplied by the Cast host only once it holds device authorization that the engine checked. */
internal fun interface AuthorizedCastReceiver {
    /** Starts listening and discovery; closing the returned session stops both and ends playback. */
    fun start(): AutoCloseable
}

/** Owned by EncoreService on the main thread. An enabled preference is not authorization. */
internal class CastReceiver {
    private var activeAuthorization: AuthorizedCastReceiver? = null
    private var session: AutoCloseable? = null

    fun update(enabled: Boolean, authorization: AuthorizedCastReceiver?) {
        val next = if (enabled) authorization else null
        if (next === activeAuthorization) return
        session?.close()
        session = null
        activeAuthorization = null
        if (next != null) {
            session = next.start()
            activeAuthorization = next
        }
    }
}
