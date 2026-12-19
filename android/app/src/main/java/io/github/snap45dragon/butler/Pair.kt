package io.github.snap45dragon.butler

import android.os.Build
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning

/** First run (or pairing with another butler): scan the code butler prints. */
@Composable
fun PairScreen(currentName: String?, pair: (String, String) -> String?, back: (() -> Unit)?) {
    val context = LocalContext.current
    var name by remember { mutableStateOf(currentName ?: Build.MODEL) }
    var link by remember { mutableStateOf("") }
    var typing by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf("") }
    val tryPair = { l: String -> error = pair(l, name).orEmpty() }

    Column(
        Modifier.safeDrawingPadding().imePadding().verticalScroll(rememberScrollState()).padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (back != null) {
            Row(Modifier.fillMaxWidth()) { TextButton(onClick = back) { Text("Cancel") } }
        }
        Spacer(Modifier.height(32.dp))
        Badge(R.drawable.sym_doorbell, MaterialTheme.colorScheme.primary, 96.dp)
        Spacer(Modifier.height(24.dp))
        Text(if (back == null) "Welcome to Butler" else "Pair again", style = MaterialTheme.typography.displaySmall, textAlign = TextAlign.Center)
        Spacer(Modifier.height(8.dp))
        Text(
            "Answer the door, see who's there and open the lock from your phone.",
            style = MaterialTheme.typography.bodyLarge,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(32.dp))
        Card {
            Column(Modifier.padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
                Step(1, "On the butler server, run", "python -m butler.pair")
                Step(2, "Name this phone", "Others see it when you answer.")
                OutlinedTextField(name, { name = it.take(40) }, label = { Text("This phone's name") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                Step(3, "Scan the code it shows", null)
            }
        }
        Spacer(Modifier.height(24.dp))
        Button(
            onClick = {
                val options = GmsBarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).build()
                GmsBarcodeScanning.getClient(context, options).startScan()
                    .addOnSuccessListener { code -> tryPair(code.rawValue.orEmpty()) }
                    .addOnFailureListener { e -> error = "The scanner failed: $e" }
                    .addOnCanceledListener { error = "" }
            },
            modifier = Modifier.fillMaxWidth().height(56.dp),
            enabled = name.isNotBlank(),
        ) {
            Sym(R.drawable.sym_qr_code_scanner, tint = MaterialTheme.colorScheme.onPrimary, size = 20.dp)
            Spacer(Modifier.width(10.dp))
            Text("Scan pairing code")
        }
        if (typing) {
            Spacer(Modifier.height(12.dp))
            OutlinedTextField(link, { link = it }, label = { Text("butler://pair link") }, singleLine = true, modifier = Modifier.fillMaxWidth())
            Spacer(Modifier.height(8.dp))
            OutlinedButton(onClick = { tryPair(link) }, enabled = link.isNotBlank() && name.isNotBlank(), modifier = Modifier.fillMaxWidth()) {
                Text("Pair")
            }
        } else {
            TextButton(onClick = { typing = true }) { Text("Paste a link instead") }
        }
        if (error.isNotEmpty()) {
            Spacer(Modifier.height(12.dp))
            Banner(error)
        }
    }
}

@Composable
private fun Step(n: Int, title: String, detail: String?) {
    Row(verticalAlignment = Alignment.Top) {
        Text("$n", style = MaterialTheme.typography.titleMedium, color = MaterialTheme.colorScheme.primary, modifier = Modifier.width(24.dp))
        Column {
            Text(title, style = MaterialTheme.typography.bodyLarge)
            detail?.let { Text(it, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant) }
        }
    }
}
