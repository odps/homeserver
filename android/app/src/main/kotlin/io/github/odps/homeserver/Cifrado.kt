package io.github.odps.homeserver

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.AtomicFile
import io.github.odps.homeserver.nucleo.Almacen
import io.github.odps.homeserver.nucleo.ClaveDispositivo
import java.io.File
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.spec.ECGenParameterSpec
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

private const val KEYSTORE = "AndroidKeyStore"

private fun llavero() = KeyStore.getInstance(KEYSTORE).apply { load(null) }

/**
 * Ficheros cifrados con una clave AES-GCM que no sale del Keystore. El nombre va en lo
 * que se comprueba: un fichero puesto en el sitio de otro no se lee.
 */
class AlmacenCifrado(contexto: Context) : Almacen {
    private val carpeta = File(contexto.noBackupFilesDir, "datos")
    val vacio get() = carpeta.list().isNullOrEmpty()

    override fun lee(nombre: String): ByteArray? = runCatching {
        val datos = AtomicFile(File(carpeta, nombre)).readFully()
        val iv = GCMParameterSpec(128, datos, 0, IV)
        Cipher.getInstance(AES).run {
            init(Cipher.DECRYPT_MODE, clave(), iv)
            updateAAD(nombre.toByteArray())
            doFinal(datos, IV, datos.size - IV)
        }
    }.getOrNull()

    override fun guarda(nombre: String, datos: ByteArray) {
        carpeta.mkdirs()
        val fichero = AtomicFile(File(carpeta, nombre))
        if (datos.isEmpty()) return fichero.delete()
        val cifrado = Cipher.getInstance(AES).run {
            init(Cipher.ENCRYPT_MODE, clave())
            updateAAD(nombre.toByteArray())
            iv + doFinal(datos)
        }
        val salida = fichero.startWrite()
        try {
            salida.write(cifrado)
            fichero.finishWrite(salida)
        } catch (e: java.io.IOException) {
            fichero.failWrite(salida)
            throw e
        }
    }

    override fun borraTodo() {
        carpeta.deleteRecursively()
        llavero().deleteEntry(ALIAS)
    }

    private fun clave(): SecretKey =
        llavero().getKey(ALIAS, null) as? SecretKey
            ?: KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE).run {
                init(
                    KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                        .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                        .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                        .setKeySize(256)
                        .build(),
                )
                generateKey()
            }

    private companion object {
        const val ALIAS = "datos"
        const val AES = "AES/GCM/NoPadding"
        const val IV = 12 // lo que pone el Keystore
    }
}

/** El par P-256 con el que este móvil demuestra que es él. La privada no se puede sacar. */
class ClaveKeystore : ClaveDispositivo {
    override fun publica(): ByteArray {
        val almacen = llavero()
        if (!almacen.containsAlias(ALIAS)) {
            KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, KEYSTORE).run {
                initialize(
                    KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_SIGN)
                        .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                        .setDigests(KeyProperties.DIGEST_SHA256)
                        .build(),
                )
                generateKeyPair()
            }
        }
        return almacen.getCertificate(ALIAS).publicKey.encoded
    }

    override fun firma(datos: ByteArray): ByteArray = Signature.getInstance("SHA256withECDSA").run {
        initSign(llavero().getKey(ALIAS, null) as PrivateKey)
        update(datos)
        sign()
    }

    override fun borra() = llavero().deleteEntry(ALIAS)

    private companion object {
        const val ALIAS = "dispositivo"
    }
}
