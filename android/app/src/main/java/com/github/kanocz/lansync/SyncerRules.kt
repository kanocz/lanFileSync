package com.github.kanocz.lansync

/**
 * A pass belongs to the address the rules picked when it started. Once
 * they pick another one, or none, it must not go on.
 */
fun shouldCancel(addrAtStart: String, addrNow: String): Boolean = addrNow != addrAtStart

enum class Outcome { DONE, BUSY, FAILED }

/** What a call of the core's Sync came to; busy is not a failure. */
fun outcome(ran: Boolean, error: String?): Outcome = when {
    error != null -> Outcome.FAILED
    !ran -> Outcome.BUSY
    else -> Outcome.DONE
}
