package com.github.kanocz.lansync

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Bundle
import android.os.Environment
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.lifecycleScope
import com.github.kanocz.lansync.core.mobile.Mobile
import java.io.File
import java.io.IOException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

class MainActivity : ComponentActivity() {
    private var pass: Job? = null // the pass this screen started
    private var configured by mutableStateOf(false)
    private var fileAccess by mutableStateOf(false)
    private var network by mutableStateOf("")
    private var ssid by mutableStateOf("")
    private var vpns by mutableStateOf(emptyList<String>())
    private var netWatch: AutoCloseable? = null
    private var perms by mutableStateOf(emptyList<Perm>())

    private val askLocation = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        settingsIfRefused(Manifest.permission.ACCESS_FINE_LOCATION)
    }
    private val askBackground = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        settingsIfRefused(Manifest.permission.ACCESS_BACKGROUND_LOCATION)
    }
    private val askNotifications = registerForActivityResult(ActivityResultContracts.RequestPermission()) { refresh() }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        Syncer.load(this)
        val saved = ConfigForm.fromJson(Syncer.readConfig(this).orEmpty())
        if (savedInstanceState == null && !granted(Manifest.permission.POST_NOTIFICATIONS)) {
            askNotifications.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
        setContent {
            val status by Syncer.status.collectAsState()
            LansyncTheme {
                Screen(status, configured, fileAccess, network, ssid, vpns, saved, perms, onSync = ::sync, onSave = ::save)
            }
        }
    }

    override fun onStart() {
        super.onStart()
        Syncer.schedule(this)
        sync()
        // The form offers the current Wi-Fi and VPN, and those change
        // while the screen is up (quick settings do not pause it).
        netWatch = Net.watch(this) { runOnUiThread(::refresh) }
    }

    // Permissions change in system settings while the screen is paused.
    override fun onResume() {
        super.onResume()
        refresh()
    }

    override fun onStop() {
        super.onStop()
        netWatch?.close()
        netWatch = null
        // Android may freeze the process now and thaw it on another
        // network, so the pass moves to background work, which is stopped
        // and restarted by the rules of WorkManager.
        if (pass?.isActive == true) {
            pass?.cancel()
            Syncer.enqueueOnce(this, delaySeconds = 0, replace = false)
        }
    }

    private fun sync() {
        if (pass?.isActive == true) return
        pass = lifecycleScope.launch {
            // A background pass may be running; wait for it instead of skipping.
            for (attempt in 1..20) {
                if (Syncer.run(this@MainActivity) != Outcome.BUSY) break
                delay(500)
            }
            refresh()
        }
    }

    private fun save(form: ConfigForm): String? {
        val json = form.toJson()
        try {
            Mobile.check(json)
            val tmp = File(noBackupFilesDir, "client.json.tmp")
            tmp.writeText(json)
            if (!tmp.renameTo(Syncer.configFile(this))) throw IOException("the config could not be saved")
        } catch (e: Exception) {
            return e.message ?: "invalid config"
        }
        Syncer.load(this)
        refresh()
        sync()
        return null
    }

    private fun granted(permission: String) = checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

    private fun open(action: String) {
        try {
            startActivity(Intent(action, Uri.parse("package:$packageName")))
        } catch (e: Exception) {
            startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
        }
    }

    // After "don't ask again" the system dialog no longer appears.
    private fun settingsIfRefused(permission: String) {
        if (!granted(permission) && !shouldShowRequestPermissionRationale(permission)) {
            open(Settings.ACTION_APPLICATION_DETAILS_SETTINGS)
        }
        refresh()
    }

    private fun refresh() {
        configured = Syncer.readConfig(this) != null
        fileAccess = Environment.isExternalStorageManager()
        ssid = Net.ssid(this)
        vpns = Net.vpnSubnets(this)
        network = describeNetwork(ssid, Net.ifaces(this))
        val fine = granted(Manifest.permission.ACCESS_FINE_LOCATION)
        perms = listOf(
            Perm("All files access", fileAccess, "The folders are in shared storage.") {
                open(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION)
            },
            Perm(
                "Location: precise, all the time",
                fine && granted(Manifest.permission.ACCESS_BACKGROUND_LOCATION),
                "Android gives the Wi-Fi name only with it. Used for wifi rules, nothing else.",
                wifiOnly = true,
            ) {
                if (!fine) {
                    askLocation.launch(
                        arrayOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION),
                    )
                } else {
                    askBackground.launch(Manifest.permission.ACCESS_BACKGROUND_LOCATION)
                }
            },
            Perm("Notifications", granted(Manifest.permission.POST_NOTIFICATIONS), "Shown for conflicts.") {
                askNotifications.launch(Manifest.permission.POST_NOTIFICATIONS)
            },
            Perm(
                "Unrestricted battery use",
                getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName),
                "Optional. Without it Android allows a few background passes a day, not one every 15 minutes.",
            ) { open(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS) },
            Perm(
                "Not paused when unused",
                packageManager.isAutoRevokeWhitelisted,
                "Otherwise Android stops the app and resets its permissions after months without opening it.",
            ) { open(Intent.ACTION_AUTO_REVOKE_PERMISSIONS) },
        )
    }
}
