package com.github.kanocz.lansync

import java.net.InetAddress
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NetworkFactsTest {
    @Test fun cleanSsid() {
        assertEquals("HomeNet", cleanSsid("\"HomeNet\""))
        assertEquals("", cleanSsid("<unknown ssid>"))
        assertEquals("", cleanSsid(null))
        assertEquals("", cleanSsid(""))
        assertEquals("a\"b", cleanSsid("\"a\"b\""))
        // Android gives a name that is not UTF-8 as hex digits without quotes.
        assertEquals("4a6f", cleanSsid("4a6f"))
        assertEquals("", cleanSsid("\"\""))
    }

    @Test fun json() {
        val ifaces = listOf(
            Iface("wlan0", false, listOf("192.168.1.23", "fe80::1%wlan0")),
            Iface("tun0", true, listOf("10.8.0.5")),
        )
        val o = JSONObject(networkJson("My \"Home\" сеть", ifaces))
        assertEquals("My \"Home\" сеть", o.getString("ssid"))
        val arr = o.getJSONArray("ifaces")
        assertEquals(2, arr.length())
        assertFalse(arr.getJSONObject(0).getBoolean("tunnel"))
        assertEquals("fe80::1%wlan0", arr.getJSONObject(0).getJSONArray("addrs").getString(1))
        assertTrue(arr.getJSONObject(1).getBoolean("tunnel"))
        assertEquals("tun0", arr.getJSONObject(1).getString("name"))
    }

    @Test fun describe() {
        val ifaces = listOf(
            Iface("wlan0", false, listOf("192.168.1.23", "fe80::1%wlan0")),
            Iface("tun0", true, listOf("10.8.0.5")),
        )
        assertEquals("Wi-Fi \"HomeNet\" · wlan0 192.168.1.23 · VPN 10.8.0.5", describeNetwork("HomeNet", ifaces))
        assertEquals("no Wi-Fi name · wlan0 192.168.1.23", describeNetwork("", ifaces.take(1)))
        assertEquals("no Wi-Fi name · no addresses", describeNetwork("", emptyList()))
    }

    @Test fun subnetOf() {
        fun at(addr: String, prefix: Int) = subnetOf(InetAddress.getByName(addr), prefix)
        // WireGuard gives the phone one address; the rule is that address.
        assertEquals("10.8.0.5/32", at("10.8.0.5", 32))
        assertEquals("10.8.0.0/24", at("10.8.0.5", 24))
        assertEquals("10.8.0.0/22", at("10.8.3.77", 22))
        assertEquals("0.0.0.0/0", at("10.8.0.5", 0))
        assertEquals("fd00:0:0:0:0:0:0:0/64", at("fd00::5", 64))
    }
}
