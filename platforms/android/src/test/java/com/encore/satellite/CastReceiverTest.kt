package com.encore.satellite

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class CastReceiverTest {
    @Test fun receivingRequiresBothTheSettingAndLiveAuthorization() {
        val events = mutableListOf<String>()
        val authorization = AuthorizedCastReceiver {
            events += "listen"
            AutoCloseable { events += "close" }
        }
        val receiver = CastReceiver()

        receiver.update(enabled = true, authorization = null)
        receiver.update(enabled = false, authorization = authorization)
        assertTrue(events.isEmpty())

        receiver.update(enabled = true, authorization = authorization)
        receiver.update(enabled = true, authorization = authorization)
        assertEquals(listOf("listen"), events)

        receiver.update(enabled = true, authorization = null)
        assertEquals(listOf("listen", "close"), events)
        receiver.update(enabled = true, authorization = authorization)
        receiver.update(enabled = false, authorization = authorization)
        assertEquals(listOf("listen", "close", "listen", "close"), events)
    }

    @Test fun newAuthorizationClosesTheOldReceiverBeforeListening() {
        var listening = false
        var replacementStarted = false
        val first = AuthorizedCastReceiver {
            listening = true
            AutoCloseable { listening = false }
        }
        val replacement = AuthorizedCastReceiver {
            assertTrue("Old receiver is still listening", !listening)
            replacementStarted = true
            AutoCloseable {}
        }
        val receiver = CastReceiver()
        receiver.update(enabled = true, authorization = first)
        receiver.update(enabled = true, authorization = replacement)
        assertTrue(replacementStarted)
    }
}
