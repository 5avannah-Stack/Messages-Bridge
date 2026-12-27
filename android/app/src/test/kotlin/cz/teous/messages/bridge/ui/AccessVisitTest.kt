package cz.teous.messages.bridge.ui

import cz.teous.messages.bridge.ui.AccessVisit.Page
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class AccessVisitTest {
    @Test
    fun aSwitchThatIsStillOffLeadsThroughTheAppPageAndBackToTheSwitch() {
        val visit = AccessVisit(canRefuse = true)
        assertEquals(Access.Off, visit.access(granted = false, refused = null))
        visit.open = Page.Switch
        assertNull(visit.back(granted = false, refused = null))
        assertEquals(Access.Refused, visit.access(granted = false, refused = null))
        visit.open = Page.AppInfo
        assertEquals(Page.Switch, visit.back(granted = false, refused = null))
        visit.open = Page.Switch
        assertNull(visit.back(granted = true, refused = null))
        assertEquals(Access.On, visit.access(granted = true, refused = null))
        // Switched off later: the first step again.
        assertEquals(Access.Off, visit.access(granted = false, refused = null))
    }

    @Test
    fun androidsOwnWordWins() {
        val visit = AccessVisit(canRefuse = true, open = Page.Switch)
        assertNull(visit.back(granted = false, refused = false))
        assertEquals(Access.Off, visit.access(granted = false, refused = false))
        assertEquals(Access.Refused, visit.access(granted = false, refused = true))
        // Back from the app page without allowing it: the step stays, and no page opens by itself.
        visit.open = Page.AppInfo
        assertNull(visit.back(granted = false, refused = true))
        assertEquals(Access.Refused, visit.access(granted = false, refused = true))
    }

    @Test
    fun anOlderAndroidRefusesNothing() {
        val visit = AccessVisit(canRefuse = false, open = Page.Switch)
        assertNull(visit.back(granted = false, refused = false))
        assertEquals(Access.Off, visit.access(granted = false, refused = false))
    }

    @Test
    fun openingTheAppAsksForNothing() = assertNull(AccessVisit(canRefuse = true).back(granted = false, refused = true))
}
