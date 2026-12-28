package cz.teous.messages.bridge.ui

import android.app.AppOpsManager
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import android.os.Process
import android.provider.Settings
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.core.net.toUri
import androidx.lifecycle.lifecycleScope
import cz.teous.messages.bridge.R
import cz.teous.messages.bridge.contract.BridgeContract
import cz.teous.messages.bridge.hub
import cz.teous.messages.bridge.wake.NetworkNotifications
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** The bridge's one page, and the ways out of it: to Messages, TStore, the source and Android's own pages (docs/OVERVIEW.md). */
class StatusActivity : ComponentActivity() {
    private var messages by mutableStateOf(MessagesApp.Missing)
    private var access by mutableStateOf(Access.Off)
    /** Whether this Messages has a page that connects one network, which one from before contract version 6 lacks. */
    private var direct by mutableStateOf(false)
    private var internet by mutableStateOf(Internet.Works)
    private val watch by lazy { InternetWatch(this) { internet = it } }
    private lateinit var visit: AccessVisit
    private var waiting: Job? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // Always black, so the bars' icons are always light.
        enableEdgeToEdge(SystemBarStyle.dark(Color.TRANSPARENT), SystemBarStyle.dark(Color.TRANSPARENT))
        preferFastestRefreshRate()
        visit = AccessVisit(
            canRefuse = Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU,
            open = savedInstanceState?.getString(OPEN)?.let(AccessVisit.Page::valueOf),
            tried = savedInstanceState?.getBoolean(TRIED) ?: false,
        )
        val hub = hub
        setContent {
            val actions = remember(direct) {
                StatusActions(
                    openMessages = ::openMessages,
                    openStore = ::openStore,
                    turnOn = { show(AccessVisit.Page.Switch) },
                    allow = { show(AccessVisit.Page.AppInfo) },
                    source = ::openSource,
                    connect = if (direct) ::connect else null,
                )
            }
            StatusScreen(hub, messages, access, internet, actions)
        }
    }

    override fun onStart() {
        super.onStart()
        watch.start()
    }

    override fun onStop() {
        watch.stop()
        super.onStop()
    }

    // All of it can change in Settings or TStore while the page is away.
    override fun onResume() {
        super.onResume()
        waiting?.cancel()
        messages = messagesApp(this)
        direct = messages == MessagesApp.Ready && packageManager.resolveActivity(BridgeContract.connectIntent(BridgeContract.WHATSAPP), 0) != null
        val granted = NetworkNotifications.granted(this)
        val refused = refused()
        val next = visit.back(granted, refused)
        access = visit.access(granted, refused)
        next?.let(::show)
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putString(OPEN, visit.open?.name)
        outState.putBoolean(TRIED, visit.tried)
    }

    /** Opens one of Android's pages with a word on what to do there, and comes back by itself once the access is on. */
    private fun show(page: AccessVisit.Page) {
        visit.open = page
        val (intent, said) = when (page) {
            AccessVisit.Page.AppInfo -> BridgeContract.bridgeSettingsIntent() to R.string.allow_there
            AccessVisit.Page.Switch -> BridgeContract.notificationAccessIntent() to if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) R.string.access_there else R.string.access_list
        }
        @Suppress("DEPRECATION")
        try {
            startActivityForResult(intent, ACCESS)
        } catch (_: ActivityNotFoundException) {
            // A phone without the switch's own page has the list.
            startActivityForResult(Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS), ACCESS)
        }
        Toast.makeText(this, said, Toast.LENGTH_LONG).show()
        waiting?.cancel()
        waiting = lifecycleScope.launch {
            while (!NetworkNotifications.granted(this@StatusActivity)) delay(500)
            finishActivity(ACCESS)
        }
    }

    /** Whether Android has refused the switch, or null: many Androids don't let an app read it about itself. */
    private fun refused(): Boolean? = if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) false else try {
        when (getSystemService(AppOpsManager::class.java).unsafeCheckOpNoThrow(RESTRICTED_SETTINGS, Process.myUid(), packageName)) {
            AppOpsManager.MODE_ALLOWED -> false
            AppOpsManager.MODE_IGNORED, AppOpsManager.MODE_ERRORED -> true
            else -> null
        }
    } catch (_: IllegalArgumentException) {
        null // An Android without the op.
    } catch (_: SecurityException) {
        null
    }

    private fun openMessages() {
        packageManager.getLaunchIntentForPackage(BridgeContract.MESSAGES_PACKAGE)?.let(::startActivity)
    }

    /** Messages' page that connects [network] on this phone; Messages comes back here once that's done. */
    private fun connect(network: String) {
        try {
            startActivity(BridgeContract.connectIntent(network))
        } catch (_: ActivityNotFoundException) {
            // Messages was changed for an older one meanwhile.
            openMessages()
        }
    }

    /** Messages' page in TStore. */
    private fun openStore() {
        val store = packageManager.getLaunchIntentForPackage(TSTORE)
        if (store == null) Toast.makeText(this, R.string.no_store, Toast.LENGTH_LONG).show()
        else startActivity(store.putExtra("$TSTORE.PATH", "/apps/messages"))
    }

    private fun openSource() {
        val url = getString(R.string.source_url)
        try {
            startActivity(Intent(Intent.ACTION_VIEW, url.toUri()))
        } catch (_: ActivityNotFoundException) {
            // No browser: the address can at least be read.
            Toast.makeText(this, url, Toast.LENGTH_LONG).show()
        }
    }

    /** Every animation at the screen's fastest rate (phone-apps android.md, Refresh rate). */
    private fun preferFastestRefreshRate() {
        @Suppress("DEPRECATION")
        val display = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) display else windowManager.defaultDisplay
        val now = display?.mode ?: return
        val fastest = display.supportedModes
            .filter { it.physicalWidth == now.physicalWidth && it.physicalHeight == now.physicalHeight }
            .maxByOrNull { it.refreshRate } ?: return
        window.attributes = window.attributes.apply { preferredDisplayModeId = fastest.modeId }
    }

    companion object {
        private const val ACCESS = 1
        private const val OPEN = "open"
        private const val TRIED = "tried"
        private const val TSTORE = "cz.teous.tstore"
        private const val RESTRICTED_SETTINGS = "android:access_restricted_settings"

        fun messagesApp(context: Context): MessagesApp {
            val pm = context.packageManager
            try {
                pm.getPackageInfo(BridgeContract.MESSAGES_PACKAGE, 0)
            } catch (_: PackageManager.NameNotFoundException) {
                return MessagesApp.Missing
            }
            val trusted = context.resources.getStringArray(R.array.trusted_callers)
            return if (trusted.any { BridgeContract.signedWith(pm, BridgeContract.MESSAGES_PACKAGE, it) }) MessagesApp.Ready else MessagesApp.Foreign
        }
    }
}
