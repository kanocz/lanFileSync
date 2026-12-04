package com.github.kanocz.lansync

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Wi-Fi or a VPN appeared: see Syncer.arm. */
class NetworkReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        // Five seconds let the network get its address, and step over the
        // window in which Android still drops the registration that fired.
        Syncer.enqueueOnce(context, delaySeconds = 5, replace = true)
    }
}
