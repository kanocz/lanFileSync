package com.github.kanocz.lansync

import android.content.ClipboardManager
import android.provider.DocumentsContract
import android.text.format.DateUtils
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp

/** One line of the permissions block. */
data class Perm(
    val label: String,
    val ok: Boolean,
    val why: String,
    val wifiOnly: Boolean = false, // needed only when the config has a wifi rule
    val fix: () -> Unit,
)

@Composable
fun LansyncTheme(content: @Composable () -> Unit) {
    val ctx = LocalContext.current
    // Every supported Android version has the system palette.
    val colors = if (isSystemInDarkTheme()) dynamicDarkColorScheme(ctx) else dynamicLightColorScheme(ctx)
    MaterialTheme(colorScheme = colors, content = content)
}

@Composable
fun Screen(
    status: Status,
    configured: Boolean,
    fileAccess: Boolean,
    network: String,
    ssid: String, // the Wi-Fi the phone is on, "" when unknown
    vpns: List<String>, // the subnets of the VPNs that are up
    saved: ConfigForm,
    perms: List<Perm>,
    onSync: () -> Unit,
    onSave: (ConfigForm) -> String?, // the error to show, or null when saved
) {
    var form by rememberSaveable(stateSaver = Saver({ it.toJson() }, { ConfigForm.fromJson(it) })) {
        mutableStateOf(saved)
    }
    var saveError by rememberSaveable { mutableStateOf<String?>(null) }
    val sum = summary(status, configured, fileAccess)

    Scaffold { inner ->
        Column(
            Modifier
                .fillMaxSize()
                .padding(inner)
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            StatusBlock(status, sum, network, onSync)
            ConflictsBlock(status)
            ConfigBlock(form, { form = it; saveError = null }, ssid, vpns, saveError) { saveError = onSave(form) }
            PermsBlock(perms.filter { !it.wifiOnly || form.hasWifiRule })
        }
    }
}

@Composable
private fun StatusBlock(status: Status, sum: Summary, network: String, onSync: () -> Unit) {
    val ctx = LocalContext.current
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                headline(status, sum),
                style = MaterialTheme.typography.titleLarge,
                color = if (sum == Summary.ERROR || sum == Summary.NO_ACCESS) MaterialTheme.colorScheme.error
                else MaterialTheme.colorScheme.onSurface,
            )
            Text("Network: $network", style = MaterialTheme.typography.bodySmall)
            for (f in status.folders) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                    Text(f.name, style = MaterialTheme.typography.bodyLarge)
                    Text(
                        when (f.state) {
                            FolderState.SYNCING -> "syncing…"
                            FolderState.FAILED -> "failed"
                            else -> f.lastSync?.let { t ->
                                val date = if (DateUtils.isToday(t)) 0 else DateUtils.FORMAT_SHOW_DATE
                                DateUtils.formatDateTime(ctx, t, DateUtils.FORMAT_SHOW_TIME or date)
                            } ?: "not synced yet"
                        },
                        style = MaterialTheme.typography.bodyMedium,
                    )
                }
                if (f.state == FolderState.FAILED && f.error != null) Problem(f.error)
                for (p in f.skipped.take(5)) Problem("skipped: $p")
                if (f.skipped.size > 5) Problem("… ${f.skipped.size - 5} more")
            }
            Button(
                onClick = onSync,
                enabled = sum != Summary.NOT_CONFIGURED && sum != Summary.SYNCING,
            ) { Text("Sync now") }
        }
    }
}

@Composable
private fun Problem(text: String) =
    Text(text, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)

@Composable
private fun ConflictsBlock(status: Status) {
    val copies = status.folders.flatMap { f -> f.conflicts.map { "${f.name}/$it" } }
    if (copies.isEmpty()) return
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("Conflicts (${copies.size})", style = MaterialTheme.typography.titleMedium)
            for (c in copies) Text(c, style = MaterialTheme.typography.bodyMedium)
            Text(
                "Merge each copy in KeePassDX, then delete it.",
                style = MaterialTheme.typography.bodySmall,
            )
        }
    }
}

@Composable
private fun ConfigBlock(
    form: ConfigForm,
    onChange: (ConfigForm) -> Unit,
    ssid: String,
    vpns: List<String>,
    error: String?,
    onSave: () -> Unit,
) {
    val ctx = LocalContext.current
    var showKey by remember { mutableStateOf(false) }
    var browsing by remember { mutableIntStateOf(-1) } // index of the folder row a directory is picked for
    val pickDir = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        val path = uri?.let { treeDocumentIdToPath(DocumentsContract.getTreeDocumentId(it)) }
        if (path != null && browsing in form.folders.indices) {
            onChange(form.copy(folders = form.folders.replaced(browsing) { it.copy(path = path) }))
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("Config", style = MaterialTheme.typography.titleMedium)
        Field("Device", form.device) { onChange(form.copy(device = it)) }

        // ponytail: the value-based field with a visual transformation is
        // deprecated since Material 3 1.5; move to OutlinedSecureTextField
        // (state-based) when the old one is removed.
        @Suppress("DEPRECATION")
        OutlinedTextField(
            value = form.key,
            onValueChange = { onChange(form.copy(key = it)) },
            label = { Text("Key") },
            singleLine = true,
            visualTransformation = if (showKey) VisualTransformation.None else PasswordVisualTransformation(),
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
            modifier = Modifier.fillMaxWidth(),
        )
        Row {
            TextButton(onClick = { showKey = !showKey }) { Text(if (showKey) "Hide key" else "Show key") }
            TextButton(onClick = {
                val clip = ctx.getSystemService(ClipboardManager::class.java).primaryClip
                val text = clip?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(ctx)
                if (!text.isNullOrBlank()) onChange(form.copy(key = text.toString().trim()))
            }) { Text("Paste key") }
        }

        Text("Servers", style = MaterialTheme.typography.titleSmall)
        Text("The first rule that matches the network is used.", style = MaterialTheme.typography.bodySmall)
        form.rules.forEachIndexed { i, r ->
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row(Modifier.fillMaxWidth(), Arrangement.SpaceBetween, Alignment.CenterVertically) {
                        KindPicker(r.kind) { k -> onChange(form.copy(rules = form.rules.replaced(i) { it.copy(kind = k, value = "") })) }
                        TextButton(onClick = { onChange(form.copy(rules = form.rules.without(i))) }) { Text("Remove") }
                    }
                    if (r.kind != RuleKind.ALWAYS) {
                        Field(if (r.kind == RuleKind.WIFI) "Wi-Fi name" else "Subnet, such as 10.8.0.0/24", r.value) { v ->
                            onChange(form.copy(rules = form.rules.replaced(i) { it.copy(value = v) }))
                        }
                    }
                    // The network the phone is on now, one tap away.
                    val current = when (r.kind) {
                        RuleKind.WIFI -> listOf(ssid).filter { it.isNotEmpty() }
                        RuleKind.VPN -> vpns
                        else -> null
                    }
                    if (current != null && current.isEmpty()) {
                        Text(
                            if (r.kind == RuleKind.WIFI) {
                                "No Wi-Fi name now. Connect to the Wi-Fi; the name needs the Location permission below."
                            } else {
                                "No VPN is up now. Connect it to pick its address here."
                            },
                            style = MaterialTheme.typography.bodySmall,
                        )
                    }
                    for (c in current.orEmpty()) {
                        if (c == r.value) continue
                        TextButton(onClick = {
                            onChange(form.copy(rules = form.rules.replaced(i) { it.copy(value = c) }))
                        }) { Text("Use current: $c") }
                    }
                    Field("Server, such as 192.168.1.10:7443", r.addr) { v ->
                        onChange(form.copy(rules = form.rules.replaced(i) { it.copy(addr = v) }))
                    }
                }
            }
        }
        OutlinedButton(onClick = { onChange(form.copy(rules = form.rules + RuleRow(RuleKind.WIFI, "", ""))) }) {
            Text("Add rule")
        }

        Text("Folders", style = MaterialTheme.typography.titleSmall)
        form.folders.forEachIndexed { i, f ->
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Field("Name, as on the server", f.name) { v ->
                        onChange(form.copy(folders = form.folders.replaced(i) { it.copy(name = v) }))
                    }
                    Field("Path", f.path) { v ->
                        onChange(form.copy(folders = form.folders.replaced(i) { it.copy(path = v) }))
                    }
                    Row(Modifier.fillMaxWidth(), Arrangement.SpaceBetween) {
                        TextButton(onClick = { browsing = i; pickDir.launch(null) }) { Text("Browse") }
                        TextButton(onClick = { onChange(form.copy(folders = form.folders.without(i))) }) { Text("Remove") }
                    }
                }
            }
        }
        OutlinedButton(onClick = { onChange(form.copy(folders = form.folders + FolderRow("", ""))) }) {
            Text("Add folder")
        }

        Button(onClick = onSave) { Text("Save") }
        if (error != null) Problem(error)
    }
}

@Composable
private fun Field(label: String, value: String, onChange: (String) -> Unit) = OutlinedTextField(
    value = value,
    onValueChange = onChange,
    label = { Text(label) },
    singleLine = true,
    // No autocorrect on names, subnets and paths.
    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
    modifier = Modifier.fillMaxWidth(),
)

@Composable
private fun KindPicker(kind: RuleKind, onPick: (RuleKind) -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        OutlinedButton(onClick = { open = true }) { Text("When: ${kind.name.lowercase()}") }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            for (k in RuleKind.entries) {
                DropdownMenuItem(text = { Text(k.name.lowercase()) }, onClick = { open = false; onPick(k) })
            }
        }
    }
}

@Composable
private fun PermsBlock(perms: List<Perm>) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("Permissions", style = MaterialTheme.typography.titleMedium)
        for (p in perms) {
            Row(Modifier.fillMaxWidth(), Arrangement.SpaceBetween, Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text("${if (p.ok) "✓" else "✗"} ${p.label}", style = MaterialTheme.typography.bodyLarge)
                    Text(p.why, style = MaterialTheme.typography.bodySmall)
                }
                if (!p.ok) TextButton(onClick = p.fix) { Text("Grant") }
            }
        }
    }
}

private fun <T> List<T>.replaced(i: Int, change: (T) -> T): List<T> = mapIndexed { j, x -> if (j == i) change(x) else x }
private fun <T> List<T>.without(i: Int): List<T> = filterIndexed { j, _ -> j != i }
