package cz.teous.messages.bridge.ui

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Handler
import android.os.Looper

/** The phone's way to the internet: none, one Android hasn't found the internet behind (a hotel's Wi-Fi), or a working one. */
enum class Internet { None, Unproven, Works }

/** Tells [changed] how the phone's internet stands, at once and with each change, from [start] to [stop]. */
class InternetWatch(context: Context, private val changed: (Internet) -> Unit) {
    private val manager = context.getSystemService(ConnectivityManager::class.java)

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) = changed(of(capabilities))
        override fun onLost(network: Network) = changed(Internet.None)
    }

    fun start() {
        // Without a network the callback stays silent, so the first word is read.
        changed(of(manager.getNetworkCapabilities(manager.activeNetwork)))
        manager.registerDefaultNetworkCallback(callback, Handler(Looper.getMainLooper()))
    }

    fun stop() = manager.unregisterNetworkCallback(callback)

    private fun of(c: NetworkCapabilities?): Internet = when {
        c == null || !c.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) -> Internet.None
        c.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) -> Internet.Works
        else -> Internet.Unproven
    }
}
