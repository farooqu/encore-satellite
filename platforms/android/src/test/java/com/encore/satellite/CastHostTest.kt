package com.encore.satellite

import org.junit.Assert.assertArrayEquals
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.net.URI
import java.security.MessageDigest

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [27])
class CastHostTest {
    @get:Rule val folder = TemporaryFolder()

    private val responses = "recorded responses".toByteArray()
    private val location = URI("https://bundles.example/responses.json")

    /** imports a source whose manifest names [responses]; downloads holds what each request returns. */
    private fun imported(pinned: String = sha256(manifest().toByteArray()), vararg downloads: ByteArray): Pair<CastAuthorizationImport, () -> Int> {
        var requests = 0
        val imports = CastAuthorizationImport(folder.newFolder("cast"), URI("https://bundles.example/manifest.json"), pinned) { _, _ ->
            downloads[requests++]
        }
        return imports to { requests }
    }

    private fun manifest() = """{"schema_version":1,"version":"test","url":"$location",""" +
        """"size":${responses.size},"sha256":"${sha256(responses)}"}"""

    private fun sha256(bytes: ByteArray) = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    @Test fun importsTheBundleThatThePinnedManifestNames() {
        val (imports, requests) = imported(downloads = arrayOf(manifest().toByteArray(), responses))
        val file = imports.bundle()
        assertArrayEquals(responses, file.readBytes())
        assertEquals(2, requests())
        // An existing import is used as it is, without downloading again.
        assertArrayEquals(responses, imports.bundle().readBytes())
        assertEquals(2, requests())
    }

    @Test fun rejectsABundleThatDiffersFromItsManifest() {
        val (imports, _) = imported(downloads = arrayOf(manifest().toByteArray(), "other responses".toByteArray()))
        assertThrows(IllegalStateException::class.java) { imports.bundle() }
        assertFalse(File(folder.root, "cast/certs.json").exists())
    }

    @Test fun rejectsAManifestThatDiffersFromThePinnedHash() {
        val (imports, requests) = imported(pinned = sha256("another manifest".toByteArray()),
            downloads = arrayOf(manifest().toByteArray(), responses))
        assertThrows(IllegalStateException::class.java) { imports.bundle() }
        assertEquals("the bundle must not be fetched", 1, requests())
        assertFalse(File(folder.root, "cast/certs.json").exists())
    }
}
