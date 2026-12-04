package com.github.kanocz.lansync

import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject

enum class FolderState { IDLE, SYNCING, OK, FAILED }

data class FolderStatus(
    val name: String,
    val state: FolderState = FolderState.IDLE,
    val error: String? = null,
    val lastSync: Long? = null, // epoch millis
    val conflicts: List<String> = emptyList(),
    val skipped: List<String> = emptyList(), // files the last pass left out
)

/**
 * What the screen shows, built from the core's events. It is saved
 * after every event because a background pass runs without the screen.
 */
data class Status(
    val server: String? = null, // null: no network rule matches
    val problem: String? = null, // why a pass could not start
    val folders: List<FolderStatus> = emptyList(),
) {
    /** Follows the config: known folders keep their history. */
    fun withFolders(names: List<String>): Status =
        copy(folders = names.map { n -> folders.find { it.name == n } ?: FolderStatus(n) })

    fun apply(e: CoreEvent, now: Long): Status = when (e.event) {
        "network" -> copy(
            server = e.server,
            problem = null,
            folders = folders.map { if (it.state == FolderState.OK) it else it.copy(state = FolderState.IDLE) },
        )
        "syncing" -> folder(e) { it.copy(state = FolderState.SYNCING, error = null, skipped = emptyList()) }
        "synced" -> folder(e) { it.copy(state = FolderState.OK, error = null, lastSync = now, conflicts = e.conflicts) }
        "error" -> folder(e) {
            if (e.path != null) it.copy(skipped = it.skipped + e.path)
            else it.copy(state = FolderState.FAILED, error = e.error)
        }
        "conflict" -> folder(e) {
            if (e.path == null || e.path in it.conflicts) it else it.copy(conflicts = it.conflicts + e.path)
        }
        else -> this
    }

    /**
     * For a pass that ended without reporting every folder, because it
     * was cancelled: nothing is syncing any more.
     */
    fun settled(): Status =
        copy(folders = folders.map { if (it.state == FolderState.SYNCING) it.copy(state = FolderState.IDLE) else it })

    private fun folder(e: CoreEvent, change: (FolderStatus) -> FolderStatus): Status {
        val name = e.folder ?: return this
        val known = if (folders.any { it.name == name }) folders else folders + FolderStatus(name)
        return copy(folders = known.map { if (it.name == name) change(it) else it })
    }

    fun toJson(): String = JSONObject()
        .putOpt("server", server)
        .putOpt("problem", problem)
        .put("folders", JSONArray(folders.map { f ->
            JSONObject()
                .put("name", f.name)
                .put("state", f.state.name)
                .putOpt("error", f.error)
                .putOpt("lastSync", f.lastSync)
                .put("conflicts", JSONArray(f.conflicts))
                .put("skipped", JSONArray(f.skipped))
        }))
        .toString()

    companion object {
        /**
         * A pass that was running when the status was saved is over: the
         * process that ran it is gone. Text that does not parse gives an
         * empty status.
         */
        fun fromJson(s: String): Status = try {
            val o = JSONObject(s)
            val fs = o.getJSONArray("folders")
            Status(
                server = o.opt("server") as? String,
                problem = o.opt("problem") as? String,
                folders = List(fs.length()) { i ->
                    val f = fs.getJSONObject(i)
                    val state = FolderState.valueOf(f.getString("state"))
                    FolderStatus(
                        name = f.getString("name"),
                        state = if (state == FolderState.SYNCING) FolderState.IDLE else state,
                        error = f.opt("error") as? String,
                        lastSync = if (f.has("lastSync")) f.getLong("lastSync") else null,
                        conflicts = f.getJSONArray("conflicts").strings(),
                        skipped = f.getJSONArray("skipped").strings(),
                    )
                },
            )
        } catch (e: JSONException) {
            Status()
        } catch (e: IllegalArgumentException) {
            Status()
        }
    }
}

private fun JSONArray.strings(): List<String> = List(length()) { getString(it) }

enum class Summary { NOT_CONFIGURED, NO_ACCESS, OFFLINE, ERROR, SYNCING, OK }

fun summary(s: Status, configured: Boolean, fileAccess: Boolean): Summary = when {
    !configured -> Summary.NOT_CONFIGURED
    !fileAccess -> Summary.NO_ACCESS
    s.problem != null -> Summary.ERROR
    s.server == null -> Summary.OFFLINE
    s.folders.any { it.state == FolderState.FAILED || it.skipped.isNotEmpty() } -> Summary.ERROR
    s.folders.any { it.state == FolderState.SYNCING } -> Summary.SYNCING
    else -> Summary.OK
}

fun headline(s: Status, sum: Summary): String = when (sum) {
    Summary.NOT_CONFIGURED -> "Not configured"
    Summary.NO_ACCESS -> "No file access"
    Summary.OFFLINE -> "No matching network"
    Summary.ERROR -> s.problem ?: "Error · ${s.server.orEmpty()}"
    Summary.SYNCING -> "Syncing… · ${s.server.orEmpty()}"
    Summary.OK -> "Synced · ${s.server.orEmpty()}"
}
