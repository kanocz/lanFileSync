package com.github.kanocz.lansync

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ConfigFormTest {
    private val form = ConfigForm(
        device = "phone",
        key = "BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc=",
        rules = listOf(
            RuleRow(RuleKind.WIFI, "HomeNet", "192.168.1.10:7443"),
            RuleRow(RuleKind.VPN, "10.8.0.0/24", "10.8.0.1:7443"),
            RuleRow(RuleKind.SUBNET, "192.168.1.0/24", "192.168.1.10:7443"),
            RuleRow(RuleKind.ALWAYS, "", "192.168.1.10:7443"),
        ),
        folders = listOf(FolderRow("keepass", "/storage/emulated/0/Sync/keepass")),
    )

    @Test fun roundTrip() {
        assertEquals(form, ConfigForm.fromJson(form.toJson()))
        val servers = JSONObject(form.toJson()).getJSONArray("servers")
        assertEquals("HomeNet", servers.getJSONObject(0).getString("wifi"))
        assertEquals("10.8.0.0/24", servers.getJSONObject(1).getString("vpn"))
        assertEquals("192.168.1.0/24", servers.getJSONObject(2).getString("subnet"))
        assertEquals(setOf("addr"), servers.getJSONObject(3).keys().asSequence().toSet())
    }

    @Test fun keyIsTrimmed() {
        val json = JSONObject(form.copy(key = "  abc=\n", device = " phone ").toJson())
        assertEquals("abc=", json.getString("key"))
        assertEquals("phone", json.getString("device"))
    }

    @Test fun quotesSurvive() {
        val odd = form.copy(rules = listOf(RuleRow(RuleKind.WIFI, "My \"Home\" сеть", "192.168.1.10:7443")))
        assertEquals(odd, ConfigForm.fromJson(odd.toJson()))
    }

    // The core refuses a condition that is present but empty. If the form
    // dropped the field instead, a wifi rule without a name would be saved
    // as a rule that matches every network.
    @Test fun emptyConditionIsSentNotDropped() {
        for (blank in listOf("", "   ")) {
            val rule = JSONObject(form.copy(rules = listOf(RuleRow(RuleKind.WIFI, blank, "192.168.1.10:7443"))).toJson())
                .getJSONArray("servers").getJSONObject(0)
            assertTrue(rule.has("wifi"))
            assertEquals("", rule.getString("wifi"))
        }
    }

    @Test fun hasWifiRule() {
        assertTrue(form.hasWifiRule)
        assertFalse(form.copy(rules = form.rules.drop(1)).hasWifiRule)
    }

    @Test fun badTextIsAnEmptyForm() {
        assertEquals(ConfigForm(), ConfigForm.fromJson("garbage"))
        assertEquals(ConfigForm(), ConfigForm.fromJson("{}"))
    }

    @Test fun treePaths() {
        assertEquals("/storage/emulated/0/Sync/keepass", treeDocumentIdToPath("primary:Sync/keepass"))
        assertEquals("/storage/emulated/0", treeDocumentIdToPath("primary:"))
        assertEquals("/storage/1A2B-3C4D/db", treeDocumentIdToPath("1A2B-3C4D:db"))
        assertNull(treeDocumentIdToPath("garbage"))
        assertNull(treeDocumentIdToPath("home:Documents"))
        assertNull(treeDocumentIdToPath("primary:../../data"))
    }
}
