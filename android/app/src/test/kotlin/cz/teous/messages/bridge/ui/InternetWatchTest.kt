package cz.teous.messages.bridge.ui

import android.app.Application
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetworkCapabilities

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [29, 35], application = Application::class)
class InternetWatchTest {
    private val context = RuntimeEnvironment.getApplication()
    private val manager = context.getSystemService(ConnectivityManager::class.java)
    private val said = mutableListOf<Internet>()
    private val watch = InternetWatch(context) { said += it }

    private fun with(vararg has: Int): NetworkCapabilities = ShadowNetworkCapabilities.newInstance().also { c -> has.forEach { shadowOf(c).addCapability(it) } }

    @Test
    fun aPhoneThatIsOfflineSaysSoAtOnce() {
        shadowOf(manager).setDefaultNetworkActive(false)
        shadowOf(manager).setActiveNetworkInfo(null)
        watch.start()
        assertEquals(listOf(Internet.None), said)
        watch.stop()
        assertTrue(shadowOf(manager).networkCallbacks.isEmpty())
    }

    @Test
    fun everyChangeIsTold() {
        watch.start()
        said.clear()
        val network = manager.activeNetwork!!
        val callback = shadowOf(manager).networkCallbacks.single()
        callback.onCapabilitiesChanged(network, with(NetworkCapabilities.NET_CAPABILITY_INTERNET))
        callback.onCapabilitiesChanged(network, with(NetworkCapabilities.NET_CAPABILITY_INTERNET, NetworkCapabilities.NET_CAPABILITY_VALIDATED))
        callback.onLost(network)
        assertEquals(listOf(Internet.Unproven, Internet.Works, Internet.None), said)
        watch.stop()
    }
}
