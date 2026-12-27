package cz.teous.messages.bridge.ui

import cz.teous.messages.bridge.ui.AccessVisit.Page

/**
 * The way through Android's own pages to the notification access. Android 13 and up can refuse the switch, and tells most
 * apps nothing about it, so whoever comes back with the access still off is offered the bridge's app page, whose menu lifts
 * the refusal, and from there the switch again (docs/CONTRACT.md, Notification access). [canRefuse] is false below 13.
 */
class AccessVisit(private val canRefuse: Boolean, var open: Page? = null, var tried: Boolean = false) {
    /** The page with the bridge's switch, and the bridge's app page. */
    enum class Page { Switch, AppInfo }

    /** The person is back from [open]. Returns the page to open next, or null. [refused] is Android's word, null when it gives none. */
    fun back(granted: Boolean, refused: Boolean?): Page? {
        val from = open
        open = null
        if (granted) {
            tried = false
            return null
        }
        if (from == Page.Switch) tried = canRefuse
        return if (from == Page.AppInfo && refused != true) Page.Switch else null
    }

    fun access(granted: Boolean, refused: Boolean?): Access = when {
        granted -> Access.On
        refused ?: tried -> Access.Refused
        else -> Access.Off
    }
}
