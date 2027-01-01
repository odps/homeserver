import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.compose)
}

android {
    namespace = "io.github.odps.homeserver"
    compileSdk = 37

    defaultConfig {
        applicationId = "io.github.odps.homeserver"
        minSdk = 29
        targetSdk = 36
        // Los pone «release app publicar»; sin ellos es una compilación de prueba.
        versionCode = providers.gradleProperty("versionCode").orNull?.toInt() ?: 1
        versionName = providers.gradleProperty("versionName").orNull ?: "prueba"
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    androidResources { localeFilters += "es" }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "reglas.pro")
            buildConfigField("boolean", "LOCAL", "false")
        }
        debug { buildConfigField("boolean", "LOCAL", "true") }
        // La de verdad, con R8, pero que habla con un servidor de este PC. Sale sin firmar.
        create("prueba") {
            initWith(getByName("release"))
            buildConfigField("boolean", "LOCAL", "true")
            matchingFallbacks += "release"
        }
    }

    sourceSets.getByName("prueba").res.directories.add("src/debug/res")

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    // Quién dependía de qué va cifrado para Google Play; aquí no pinta nada.
    dependenciesInfo {
        includeInApk = false
        includeInBundle = false
    }

    lint {
        warningsAsErrors = true
        abortOnError = true
        // La 36 es la del encargo, y una versión nueva de algo no puede poner en rojo lo que no ha cambiado.
        disable += setOf("OldTargetApi", "GradleDependency", "NewerVersionAvailable", "AndroidGradlePluginVersion")
    }
}

kotlin {
    compilerOptions { jvmTarget = JvmTarget.JVM_17 }
}

dependencies {
    implementation(project(":nucleo"))
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.material3)
    implementation(libs.compose.preview)
    implementation(libs.activity.compose)
    implementation(libs.lifecycle.compose)
    implementation(libs.navigation.compose)
    implementation(libs.browser)
    implementation(libs.work)
    implementation(libs.unifiedpush)
    implementation(libs.unifiedpush.fcm)
    debugImplementation(libs.compose.tooling)
    testImplementation(libs.junit)
}

/** Los icon.svg de las apps, dentro de esta: así no hay dos dibujos que mantener. */
abstract class CopiaIconos : DefaultTask() {
    @get:InputFiles
    @get:PathSensitive(PathSensitivity.RELATIVE)
    abstract val dibujos: ConfigurableFileCollection

    @get:OutputDirectory
    abstract val salida: DirectoryProperty

    @TaskAction
    fun copia() {
        val destino = salida.get().asFile.resolve("iconos")
        destino.deleteRecursively()
        // <app>/web/static/icon.svg → iconos/<app>.svg; el del servidor es «hub», y el de Dossier ya se llama así
        dibujos.forEach { it.copyTo(destino.resolve(if (it.name == "icon.svg") it.parentFile.parentFile.parentFile.name + ".svg" else it.name)) }
    }
}

val copiaIconos = tasks.register<CopiaIconos>("copiaIconos") {
    dibujos.from(fileTree(rootDir.resolve("../apps")) { include("*/web/static/icon.svg", "*/web/assets/icon.svg") })
    dibujos.from(rootDir.resolve("../internal/gateway/hub/web/static/icon.svg"), rootDir.resolve("../internal/gateway/hub/web/static/dossier.svg"))
}

androidComponents.onVariants { it.sources.assets?.addGeneratedSourceDirectory(copiaIconos, CopiaIconos::salida) }

/** El lector de libros de la web, dentro de esta: con el mismo, la posición es la misma. Sin pdf.js, que son 3 MB. */
abstract class CopiaLector @Inject constructor(private val ficheros: FileSystemOperations) : DefaultTask() {
    @get:InputFiles
    @get:PathSensitive(PathSensitivity.RELATIVE)
    abstract val lector: ConfigurableFileCollection

    @get:OutputDirectory
    abstract val salida: DirectoryProperty

    @TaskAction
    fun copia() {
        ficheros.sync {
            from(lector.asFileTree)
            into(salida.dir("libros/foliate"))
        }
    }
}

val copiaLector = tasks.register<CopiaLector>("copiaLector") {
    lector.from(fileTree(rootDir.resolve("../apps/libros/web/vendor/foliate")) { exclude("pdf.js", "vendor/pdfjs/**", "ui/**") })
    lector.from(rootDir.resolve("../apps/libros/web/assets/disarm.js"))
}

androidComponents.onVariants { it.sources.assets?.addGeneratedSourceDirectory(copiaLector, CopiaLector::salida) }

tasks.withType<Test>().configureEach {
    // Tokens.kt se compara con lo que pone la web.
    val raiz = rootDir.resolve("..")
    listOf("platform/ui/tokens.json", "internal/gateway/hub/hub.go", "apps/noticias/web.go", "apps/asistente/app.go", "apps/compra/web.go", "apps/libros/web/assets/app.css",
        "apps/agenda/web.go", "apps/cartera/web.go", "apps/casa/web.go", "apps/coche/web.go", "apps/entreno/web.go", "apps/gastos/web.go", "apps/habitos/web.go", "apps/hilo/web.go", "apps/leer/web.go", "apps/papeles/web.go", "apps/series/web.go").forEach {
        inputs.file(raiz.resolve(it)).withPathSensitivity(PathSensitivity.RELATIVE)
    }
    systemProperty("raiz", raiz.path)
}
