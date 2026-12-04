package com.github.kanocz.lansync

import org.json.JSONException
import org.json.JSONObject

/**
 * One event from the core, a line of the protocol that
 * cmd/lansync/testdata/ui-events.jsonl lists in full.
 */
data class CoreEvent(
    val event: String,
    val folder: String?,
    val path: String?,
    val error: String?,
    val server: String?,
    val conflicts: List<String>,
)

/** Returns null for a line that is not an event object. */
fun decodeEvent(line: String): CoreEvent? = try {
    val o = JSONObject(line)
    val event = o.opt("event") as? String
    if (event.isNullOrEmpty()) null
    else CoreEvent(
        event = event,
        folder = o.opt("folder") as? String,
        path = o.opt("path") as? String,
        error = o.opt("error") as? String,
        server = o.opt("server") as? String,
        conflicts = o.optJSONArray("conflicts")?.let { a -> List(a.length()) { a.getString(it) } } ?: emptyList(),
    )
} catch (e: JSONException) {
    null
}
