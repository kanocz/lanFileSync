package com.github.kanocz.lansync

import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject

enum class RuleKind(val field: String?) { WIFI("wifi"), VPN("vpn"), SUBNET("subnet"), ALWAYS(null) }

data class RuleRow(val kind: RuleKind, val value: String, val addr: String)
data class FolderRow(val name: String, val path: String)

/**
 * The config as the form edits it. The text form is the client.json of
 * the desktop clients; the core checks it, this class does not.
 */
data class ConfigForm(
    val device: String = "",
    val key: String = "",
    val rules: List<RuleRow> = emptyList(),
    val folders: List<FolderRow> = emptyList(),
) {
    val hasWifiRule: Boolean get() = rules.any { it.kind == RuleKind.WIFI }

    /** Every field is trimmed: a pasted key often ends with a newline. */
    fun toJson(): String = JSONObject()
        .put("device", device.trim())
        .put("key", key.trim())
        .put("servers", JSONArray(rules.map { r ->
            JSONObject().apply {
                r.kind.field?.let { put(it, r.value.trim()) }
                put("addr", r.addr.trim())
            }
        }))
        .put("folders", JSONArray(folders.map { JSONObject().put("name", it.name.trim()).put("path", it.path.trim()) }))
        .toString()

    companion object {
        /** Text that does not parse gives an empty form. */
        fun fromJson(s: String): ConfigForm = try {
            val o = JSONObject(s)
            val servers = o.optJSONArray("servers") ?: JSONArray()
            val folders = o.optJSONArray("folders") ?: JSONArray()
            ConfigForm(
                device = o.optString("device"),
                key = o.optString("key"),
                rules = List(servers.length()) { i ->
                    val r = servers.getJSONObject(i)
                    val kind = RuleKind.entries.firstOrNull { it.field != null && r.has(it.field) } ?: RuleKind.ALWAYS
                    RuleRow(kind, kind.field?.let(r::optString).orEmpty(), r.optString("addr"))
                },
                folders = List(folders.length()) { i ->
                    val f = folders.getJSONObject(i)
                    FolderRow(f.optString("name"), f.optString("path"))
                },
            )
        } catch (e: JSONException) {
            ConfigForm()
        }
    }
}

private val volumeId = Regex("[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}")

/**
 * Turns the document id of a directory picked in the system dialog,
 * such as "primary:Sync/keepass", into the path the core opens. Returns
 * null for a place that has no path in shared storage.
 */
fun treeDocumentIdToPath(documentId: String): String? {
    val volume = documentId.substringBefore(':', "")
    val rest = documentId.substringAfter(':', "").trim('/')
    if (rest.split('/').any { it == ".." }) return null
    val root = when {
        volume == "primary" -> "/storage/emulated/0"
        volumeId.matches(volume) -> "/storage/$volume"
        else -> return null
    }
    return if (rest.isEmpty()) root else "$root/$rest"
}
