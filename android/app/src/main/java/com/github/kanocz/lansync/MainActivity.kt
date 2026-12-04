package com.github.kanocz.lansync

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import com.github.kanocz.lansync.core.mobile.Mobile

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // An empty config is rejected; the message proves the core loaded.
        val text = try {
            Mobile.pick("{}", "{}")
        } catch (e: Exception) {
            e.message ?: "error"
        }
        setContent { MaterialTheme { Text("core: $text") } }
    }
}
