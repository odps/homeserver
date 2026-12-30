package io.github.odps.homeserver.nucleo

import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.charset.Charset
import java.util.zip.Inflater
import java.util.zip.InflaterInputStream

// La página de un PDF o de un cómic, como la escribe la web: foliate-js les pone un `spine` inventado, con un
// elemento por página, y en un CFI cada elemento cuenta dos.

fun lugarDePagina(i: Int) = "epubcfi(/6/${2 * (i + 1)})"

/** null: no es una de las [cuantas] que hay. */
fun paginaDe(lugar: String, cuantas: Int): Int? {
    val n = Regex("""^epubcfi\(/6/(\d+)""").find(lugar)?.groupValues?.get(1)?.toIntOrNull() ?: return null
    return (n / 2 - 1).takeIf { n % 2 == 0 && it in 0 until cuantas }
}

// Las de comic-book.js, y en minúsculas como allí: con otras, no serían las mismas páginas.
private val IMAGENES = listOf(".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp", ".svg", ".jxl", ".avif")
private const val MAX_INDICE = 32 shl 20
private const val MAX_FICHEROS = 20_000
private const val MAX_IMAGEN = 64 shl 20

/**
 * Las páginas de un CBZ, que es un zip con imágenes. Se lee del [fichero] cifrado, sin una copia en claro, y
 * java.util.zip solo abre ficheros del disco. [orden]: el de los nombres, como `Intl.Collator` con `numeric`.
 */
class LibroComic(private val fichero: Fichero, orden: Comparator<String>) {
    private class Pagina(val nombre: String, val en: Long, val ocupa: Long, val entera: Long, val metodo: Int, val cifrada: Boolean)

    private val hojas = indice().filter { p -> IMAGENES.any { p.nombre.endsWith(it) } }.sortedWith { a, b -> orden.compare(a.nombre, b.nombre) }
    private val pesan = hojas.runningFold(0L) { van, p -> van + p.entera }

    val paginas get() = hojas.size

    init {
        if (hojas.isEmpty()) throw IOException("sin páginas")
    }

    /** De 0 a 1, por peso y contando esta, como en la web. */
    fun parte(i: Int): Double = if (pesan.last() == 0L) (i + 1.0) / paginas else pesan[i + 1].toDouble() / pesan.last()

    /** La página por la que se va con [parte] leído. */
    fun paginaEn(parte: Double): Int = hojas.indices.firstOrNull { parte(it) >= parte - 1e-6 } ?: (paginas - 1)

    /** La imagen, tal cual. */
    @Throws(IOException::class)
    fun pagina(i: Int): ByteArray {
        val p = hojas[i]
        if (p.cifrada || p.ocupa > MAX_IMAGEN || p.entera > MAX_IMAGEN) throw IOException("no se puede leer")
        val alto = trozo(p.en, 30)
        if (alto.getInt(0) != 0x04034b50) throw IOException("zip roto")
        val datos = trozo(p.en + 30 + alto.corto(26) + alto.corto(28), p.ocupa.toInt()).array()
        return when (p.metodo) {
            0 -> datos
            8 -> {
                val inflador = Inflater(true)
                try {
                    InflaterInputStream(ByteArrayInputStream(datos), inflador).use { s ->
                        val sale = ByteArrayOutputStream(p.entera.toInt())
                        val b = ByteArray(64 * 1024)
                        while (true) {
                            val n = s.read(b)
                            if (n < 0) break
                            // Lo que dice el índice puede no ser verdad.
                            if (sale.size() + n > MAX_IMAGEN) throw IOException("demasiado grande")
                            sale.write(b, 0, n)
                        }
                        sale.toByteArray()
                    }
                } finally {
                    inflador.end()
                }
            }
            else -> throw IOException("no se puede leer")
        }
    }

    private fun indice(): List<Pagina> {
        // El final del zip, que dice dónde está el índice: lo último, menos un comentario de 64 KB como mucho.
        val desde = maxOf(0, fichero.tamano - 65_557)
        val cola = trozo(desde, (fichero.tamano - desde).toInt())
        val fin = (cola.capacity() - 22 downTo 0).firstOrNull { cola.getInt(it) == 0x06054b50 } ?: throw IOException("no es un zip")
        val largo = cola.largo(fin + 12)
        if (largo > MAX_INDICE || cola.largo(fin + 16) == 0xffffffffL) throw IOException("demasiado grande")
        // Si tiene algo pegado delante, todo está corrido.
        val corrido = desde + fin - largo - cola.largo(fin + 16)
        val b = trozo(cola.largo(fin + 16) + corrido, largo.toInt())
        val hay = ArrayList<Pagina>()
        var i = 0
        while (i + 46 <= b.capacity() && b.getInt(i) == 0x02014b50) {
            if (hay.size == MAX_FICHEROS) throw IOException("demasiadas páginas")
            val (nombre, extra, nota) = listOf(b.corto(i + 28), b.corto(i + 30), b.corto(i + 32))
            if (i + 46 + nombre > b.capacity()) throw IOException("zip roto")
            val marcas = b.corto(i + 8)
            hay += Pagina(
                String(b.array(), i + 46, nombre, if (marcas and 0x800 != 0) Charsets.UTF_8 else ANTIGUO),
                b.largo(i + 42) + corrido, b.largo(i + 20), b.largo(i + 24), b.corto(i + 10), marcas and 1 != 0,
            )
            i += 46 + nombre + extra + nota
        }
        return hay
    }

    private fun trozo(desde: Long, cuantos: Int): ByteBuffer {
        val b = ByteArray(cuantos)
        if (desde < 0 || cuantos == 0 || fichero.lee(desde, b) != cuantos) throw IOException("zip roto")
        return ByteBuffer.wrap(b).order(ByteOrder.LITTLE_ENDIAN)
    }

    private fun ByteBuffer.corto(i: Int) = getShort(i).toInt() and 0xffff
    private fun ByteBuffer.largo(i: Int) = getInt(i).toLong() and 0xffffffffL
}

/** El de los nombres de un zip que no dice que sean UTF-8. */
private val ANTIGUO: Charset = runCatching { Charset.forName("IBM437") }.getOrDefault(Charsets.ISO_8859_1)
