package io.github.odps.homeserver

import android.net.Uri
import io.github.odps.homeserver.nucleo.Fallo
import io.github.odps.homeserver.nucleo.Homeserver
import io.github.odps.homeserver.nucleo.fallo
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** Por dónde va unir el móvil. */
sealed interface Paso {
    /** Escribir la dirección, o llegar desde la página de descargas. */
    data object Direccion : Paso

    /** Nada se conecta hasta que la persona ve la dirección y dice que sí. */
    data class Confirmar(val servidor: String) : Paso
    data class EnNavegador(val servidor: String) : Paso
    data object Uniendo : Paso
}

/**
 * Unir y separar este móvil. Vive con el proceso y no con la pantalla; si Android lo mata
 * mientras la persona está en el navegador, la vuelta sale adelante con lo que guardó el núcleo.
 */
class Union(private val nucleo: Homeserver, private val ambito: CoroutineScope) {
    private val _paso = MutableStateFlow<Paso>(Paso.Direccion)
    val paso: StateFlow<Paso> = _paso.asStateFlow()

    /** Qué ha salido mal, para la primera pantalla. */
    private val _error = MutableStateFlow<String?>(null)
    val error: StateFlow<String?> = _error.asStateFlow()

    /** Algo que decir con la cuenta ya unida; se quita al enseñarlo. */
    val dice = MutableStateFlow<String?>(null)

    /** La última dirección, para corregirla sin escribirla entera. */
    var escrita = ""
        private set

    private var laQuita = false

    init {
        ambito.launch {
            var habia = false
            nucleo.vinculo.collect { v ->
                // Lo ha quitado el servidor: hay que decir por qué se ha vaciado la app.
                if (v == null && habia && !laQuita) _error.value = Fallo.Desvinculado.texto
                habia = v != null
                laQuita = false
            }
        }
    }

    /** Un enlace con el que han abierto la app. Lo puede mandar cualquiera. */
    fun llega(enlace: Uri) {
        when (enlace.host) {
            "vinculado" -> if (!esDeOtraVez(enlace)) termina(enlace.toString())
            "servidor" -> {
                val v = nucleo.vinculo.value
                if (v != null) {
                    dice.value = "Este móvil ya está unido a tu cuenta. Para cambiar de servidor, desvincúlalo antes en «Yo»."
                } else if (enlace.isHierarchical) {
                    propone(enlace.getQueryParameter("u").orEmpty())
                }
            }
        }
    }

    /** La vuelta de una unión que no es la que está a medias: como si no hubiera llegado. */
    fun esDeOtraVez(enlace: Uri) = enlace.host == "vinculado" && nucleo.esDeOtraVez(enlace.toString())

    fun propone(direccion: String) {
        escrita = direccion
        val r = Homeserver.normaliza(direccion, BuildConfig.LOCAL)
        _error.value = r.fallo()?.texto
        _paso.value = r.fold({ Paso.Confirmar(it) }, { Paso.Direccion })
    }

    fun otraDireccion() {
        _error.value = null
        _paso.value = Paso.Direccion
    }

    /** Da la dirección que abrir en el navegador, o null si no se puede empezar. */
    suspend fun empieza(servidor: String): String? {
        val r = withContext(Dispatchers.IO) { nucleo.empiezaVinculo(servidor) }
        _error.value = r.fallo()?.texto
        r.onSuccess { _paso.value = Paso.EnNavegador(servidor) }
        return r.getOrNull()
    }

    private fun termina(retorno: String) {
        if (nucleo.vinculo.value != null || _paso.value == Paso.Uniendo) return
        val antes = (_paso.value as? Paso.EnNavegador)?.servidor
        _paso.value = Paso.Uniendo
        _error.value = null
        ambito.launch {
            val r = withContext(Dispatchers.IO) { nucleo.terminaVinculo(retorno) }
            _error.value = r.fallo()?.texto
            // Si falla, la dirección ya está puesta para volver a intentarlo.
            _paso.value = if (r.isFailure && antes != null) Paso.Confirmar(antes) else Paso.Direccion
        }
    }

    suspend fun desvincula() {
        laQuita = true
        val r = nucleo.desvincula()
        if (r.isFailure) {
            _error.value = "Este móvil ya no tiene nada tuyo, pero tu servidor no se ha enterado. Quítalo también en Mi cuenta, desde el navegador."
        }
    }
}
