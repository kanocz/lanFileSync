package com.github.kanocz.lansync

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.wifi.WifiManager

/** The facts about the network that the core's rules are checked against. */
object Net {
    private fun cm(ctx: Context) = ctx.getSystemService(ConnectivityManager::class.java)

    /**
     * The Wi-Fi name, or "" when Android will not tell: without precise
     * location, in the background without background location, or with
     * location switched off on the device.
     */
    fun ssid(ctx: Context): String {
        val wifi = ctx.applicationContext.getSystemService(WifiManager::class.java)
        // The replacement API delivers the name only to a callback; this
        // call answers at once, which a pass that is about to start needs.
        @Suppress("DEPRECATION")
        return cleanSsid(wifi.connectionInfo?.ssid)
    }

    fun ifaces(ctx: Context): List<Iface> {
        val cm = cm(ctx)
        @Suppress("DEPRECATION")
        return cm.allNetworks.mapNotNull { n ->
            val link = cm.getLinkProperties(n) ?: return@mapNotNull null
            val caps = cm.getNetworkCapabilities(n) ?: return@mapNotNull null
            Iface(
                name = link.interfaceName.orEmpty(),
                tunnel = caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN),
                addrs = link.linkAddresses.mapNotNull { it.address.hostAddress },
            )
        }
    }

    /**
     * What a vpn rule can be filled with right now: the subnet of each
     * address on a VPN that is up. Android gives other apps no name for
     * a VPN, so its address is all there is to tell one from another.
     */
    fun vpnSubnets(ctx: Context): List<String> {
        val cm = cm(ctx)
        @Suppress("DEPRECATION")
        return cm.allNetworks
            .filter { cm.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }
            .flatMap { cm.getLinkProperties(it)?.linkAddresses.orEmpty() }
            .filterNot { it.address.isLinkLocalAddress }
            .map { subnetOf(it.address, it.prefixLength) }
            .distinct()
    }

    /** Whether a network of this transport is up. */
    fun has(ctx: Context, transport: Int): Boolean {
        val cm = cm(ctx)
        @Suppress("DEPRECATION")
        return cm.allNetworks.any { cm.getNetworkCapabilities(it)?.hasTransport(transport) == true }
    }

    fun json(ctx: Context): String = networkJson(ssid(ctx), ifaces(ctx))

    /** A request that matches every network, VPNs included. */
    fun anyNetwork(): NetworkRequest =
        NetworkRequest.Builder().removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN).build()

    /** Calls onChange on every change of any network until closed. */
    fun watch(ctx: Context, onChange: () -> Unit): AutoCloseable {
        val cm = cm(ctx)
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) = onChange()
            override fun onLost(network: Network) = onChange()
            override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) = onChange()
            override fun onLinkPropertiesChanged(network: Network, link: LinkProperties) = onChange()
        }
        cm.registerNetworkCallback(anyNetwork(), cb)
        return AutoCloseable { cm.unregisterNetworkCallback(cb) }
    }
}
