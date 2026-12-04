package com.github.kanocz.lansync

import java.net.InetAddress
import org.json.JSONArray
import org.json.JSONObject

/** One network Android reports; tunnel is true for a VPN. */
data class Iface(val name: String, val tunnel: Boolean, val addrs: List<String>)

/**
 * Android wraps a Wi-Fi name in quotes and answers "<unknown ssid>"
 * when it will not tell. The result is the bare name, or "".
 */
fun cleanSsid(raw: String?): String = when {
    raw.isNullOrEmpty() || raw == "<unknown ssid>" -> ""
    raw.length >= 2 && raw.startsWith('"') && raw.endsWith('"') -> raw.substring(1, raw.length - 1)
    else -> raw
}

/** The network as the core's Pick and Sync take it. */
fun networkJson(ssid: String, ifaces: List<Iface>): String = JSONObject()
    .put("ssid", ssid)
    .put("ifaces", JSONArray(ifaces.map {
        JSONObject().put("name", it.name).put("tunnel", it.tunnel).put("addrs", JSONArray(it.addrs))
    }))
    .toString()

/** The "Network:" line: what the rules are checked against. */
fun describeNetwork(ssid: String, ifaces: List<Iface>): String {
    val wifi = if (ssid.isEmpty()) "no Wi-Fi name" else "Wi-Fi \"$ssid\""
    val nets = ifaces.mapNotNull { i ->
        // Link-local addresses match no sensible rule and only add noise.
        val addrs = i.addrs.filterNot { it.startsWith("fe80:", ignoreCase = true) }
        if (addrs.isEmpty()) null else "${if (i.tunnel) "VPN" else i.name} ${addrs.joinToString(", ")}"
    }
    return (listOf(wifi) + nets.ifEmpty { listOf("no addresses") }).joinToString(" · ")
}

/** addr/prefix with the host bits cleared: the form a vpn or subnet rule takes. */
fun subnetOf(addr: InetAddress, prefix: Int): String {
    val b = addr.address
    for (i in b.indices) {
        val keep = (prefix - 8 * i).coerceIn(0, 8)
        b[i] = (b[i].toInt() and (0xFF shl (8 - keep))).toByte()
    }
    return "${InetAddress.getByAddress(b).hostAddress}/$prefix"
}
