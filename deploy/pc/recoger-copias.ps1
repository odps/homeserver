# Recoge en el PC las copias de seguridad cifradas del homeserver y las comprueba.
#
# Trae por SSH (Tailscale o, si no, la red local) las copias nuevas de
# ~/srv/backups/copias, con su índice y los libros que falten (objetos\, cada uno
# una sola vez; el formato está en cmd/copias/formato). Antes de darlas por
# buenas compara el SHA-256 de cada fichero con el del móvil y con el del índice y
# mira que no falte ningún libro. Solo entonces deja en el móvil la marca
# .recogida, con el nombre de la última: el panel la enseña y avisa si se queda
# vieja.
#
# En el PC quedan las 14 más recientes y la última de cada mes durante un año, y
# los libros que necesite alguna de ellas.
#
# También recuerda, con un aviso de Windows, lo que no puede hacer solo: encender
# el móvil si hace días que no llega una copia nueva y ensayar la restauración una
# vez al mes («copias ensayo», que necesita la clave privada).
#
# Lo lanza una tarea programada de Windows al iniciar sesión y cada 4 horas
# (deploy/pc/instalar-tarea.ps1). Usa los alias de ~/.ssh/config (xperia-ts,
# xperia), con la clave de siempre y sin pedir nada.
param(
	[string]$Destino = (Join-Path $env:USERPROFILE "Documents\xperia\copias"),
	[string[]]$Hosts = @("xperia-ts", "xperia"),
	# Clave privada con la que probar además que se abren. Sin ella se comprueba todo
	# lo demás; lo normal es no darla, para no tenerla a mano en el PC.
	[string]$Clave = "",
	[double]$MinLibreGB = 5,
	[switch]$SinAvisos # solo al registro
)
$ErrorActionPreference = "Stop"
$remoteDir = "srv/backups/copias"
$reCopia = '^homeserver-\d{8}-\d{4}\.tar\.gz\.age$'
$reObjeto = '^[0-9a-f]{64}\.age$'
$objetos = Join-Path $Destino "objetos"
$llegada = Join-Path $Destino ".recibiendo"
New-Item -ItemType Directory -Force $Destino, $objetos | Out-Null
$log = Join-Path $Destino "recogida.log"

function Log([string]$msg) {
	$line = "{0:yyyy-MM-dd HH:mm:ss} {1}" -f (Get-Date), $msg
	Add-Content -Path $log -Value $line -Encoding UTF8
	Write-Output $line
}

$sshOpts = @("-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=4")

# Con "Stop", PowerShell 5.1 se para en cuanto un programa escribe algo en stderr.
function Remoto([string]$h, [string]$orden) {
	$ErrorActionPreference = "Continue"
	$out = & ssh @sshOpts $h $orden 2>$null
	if ($LASTEXITCODE -ne 0) { return $null }
	return , @($out)
}

# Trae ficheros de $remoteDir a $llegada, todos por la misma conexión. Los que
# fallen no llegan; quien llama comprueba lo que ha llegado.
function Traer([string[]]$rutas) {
	if ($rutas.Count -eq 0) { return }
	$ErrorActionPreference = "Continue"
	$lote = @($rutas | ForEach-Object { '-get "{0}/{1}" "{2}"' -f $remoteDir, $_, ($_ -split "/")[-1] })
	Set-Content -Path (Join-Path $llegada "lote.txt") -Value $lote -Encoding ASCII
	# Desde la carpeta y con nombres sueltos: la ruta del usuario puede llevar tildes.
	Push-Location $llegada
	try { & sftp @sshOpts -q -b lote.txt $hostOk 2>$null | Out-Null } finally { Pop-Location }
}

function Suma([string]$ruta) {
	if (-not (Test-Path -LiteralPath $ruta)) { return "" }
	return (Get-FileHash -Algorithm SHA256 -LiteralPath $ruta).Hash.ToLowerInvariant()
}

function RutaIndice([string]$copia) { return $copia -replace '\.tar\.gz\.age$', '.indice.json' }

# Lee un índice; error si no se entiende. $null si no está (copias de antes).
function LeerIndice([string]$ruta) {
	if (-not (Test-Path -LiteralPath $ruta)) { return $null }
	$i = Get-Content -LiteralPath $ruta -Raw -Encoding UTF8 | ConvertFrom-Json
	if ($i.formato -ne 2 -or $i.sha256 -notmatch '^[0-9a-f]{64}$') { throw "índice que no se entiende" }
	foreach ($o in $i.objetos) {
		if ($o.nombre -notmatch $reObjeto -or $o.sha256 -notmatch '^[0-9a-f]{64}$') { throw "índice que no se entiende" }
	}
	return $i
}

# Los objetos de un índice que no están en el PC, o no enteros.
function Faltan($indice) {
	return , @($indice.objetos | Where-Object {
			$f = Get-Item -LiteralPath (Join-Path $objetos $_.nombre) -ErrorAction SilentlyContinue
			$_ -and (-not $f -or $f.Length -ne $_.tamano)
		})
}

# Trae los objetos que falten y se queda con los que cuadren. Dice cuántos no.
function TraerObjetos($lista) {
	Traer @($lista | ForEach-Object { "objetos/" + $_.nombre })
	$mal = 0
	foreach ($o in $lista) {
		$f = Join-Path $llegada $o.nombre
		if ((Suma $f) -eq $o.sha256) {
			Move-Item -Force -LiteralPath $f (Join-Path $objetos $o.nombre)
		} else {
			$mal++
		}
	}
	return $mal
}

# Un aviso de Windows, como mucho cada $dias días.
function Recordar([string]$que, [int]$dias, [string]$texto) {
	$marca = Join-Path $Destino ".recordado-$que"
	$antes = Get-Item -LiteralPath $marca -Force -ErrorAction SilentlyContinue
	if ($antes -and $antes.LastWriteTime -gt (Get-Date).AddDays(-$dias)) { return }
	Set-Content -LiteralPath $marca -Value "" -Encoding ASCII -Force
	Log "RECORDATORIO: $texto"
	if ($SinAvisos) { return }
	try {
		[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
		$xml = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
		$t = $xml.GetElementsByTagName("text")
		$t.Item(0).AppendChild($xml.CreateTextNode("Copias del homeserver")) | Out-Null
		$t.Item(1).AppendChild($xml.CreateTextNode($texto)) | Out-Null
		$id = "{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe"
		[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($id).Show([Windows.UI.Notifications.ToastNotification]::new($xml))
	} catch {
		Log "No se ha podido enseñar el aviso: $($_.Exception.Message)"
	}
}

function Locales { return , @(Get-ChildItem -LiteralPath $Destino -Filter "homeserver-*.tar.gz.age" | Where-Object { $_.Name -match $reCopia } | Sort-Object Name -Descending) }

# Las que se quedan en el PC: las 14 más recientes y la más reciente de cada uno de
# los últimos 12 meses.
function Conservar([string[]]$nombres) {
	$keep = @{}
	$meses = @{}
	$i = 0
	foreach ($n in ($nombres | Sort-Object -Unique -Descending)) {
		if ($i -lt 14) { $keep[$n] = $true }
		$mes = $n.Substring(11, 6) # homeserver-AAAAMM…
		if (-not $meses.ContainsKey($mes) -and $meses.Count -lt 12) {
			$meses[$mes] = $true
			$keep[$n] = $true
		}
		$i++
	}
	return $keep
}

function Fecha([string]$copia) { return [datetime]::ParseExact($copia.Substring(11, 13), "yyyyMMdd-HHmm", [Globalization.CultureInfo]::InvariantCulture) }

# Una con fecha de pasado mañana se hizo con el reloj del móvil adelantado. Se guarda,
# pero no cuenta como la última: taparía que las de después no llegan.
function ConFechaBuena([string]$copia) { return (Fecha $copia) -le (Get-Date).AddDays(1) }

function Recordatorios {
	$ultima = (Locales) | Where-Object { ConFechaBuena $_.Name } | Select-Object -First 1
	if (-not $ultima) {
		Recordar "ninguna" 1 "Aún no hay ninguna copia en este PC. Mira en el panel, en «Copias», si está puesta la clave y si las copias salen bien."
		return
	}
	$fecha = Fecha $ultima.Name
	if ($fecha -lt (Get-Date).AddDays(-3)) {
		Recordar "vieja" 1 "La última copia es del $($fecha.ToString('dd/MM/yyyy')). Mira si el móvil está encendido y con Tailscale, y si el panel dice que las copias fallan."
	}
	$hecho = $null
	try { $hecho = [datetime](Get-Content -LiteralPath (Join-Path $Destino "ensayo.json") -Raw -Encoding UTF8 | ConvertFrom-Json).fecha } catch { }
	if (-not $hecho -or $hecho.ToLocalTime() -lt (Get-Date).AddDays(-31)) {
		$cuando = if ($hecho) { "El último ensayo de restauración es del $($hecho.ToLocalTime().ToString('dd/MM/yyyy'))" } else { "Nunca se ha ensayado la restauración de las copias" }
		$herramienta = Join-Path $env:USERPROFILE ".homeserver\copias.exe"
		$orden = if (Test-Path -LiteralPath $herramienta) { "& `"$herramienta`"" } else { "en la carpeta del homeserver, go run ./cmd/copias" }
		Recordar "ensayo" 7 "$cuando. Con Docker abierto: $orden ensayo `"$($ultima.FullName)`""
	}
	if (Test-Path -LiteralPath (Join-Path $env:USERPROFILE ".homeserver\claves-publicas.json")) {
		Recordar "claves" 90 "Mira que sigan estando y al día tus dos copias de la carpeta de las claves (.homeserver) fuera del PC. Sin ellas, si se rompe el disco no se abren las copias de seguridad."
	}
}

# Una sola recogida a la vez: la tarea y una a mano compartirían $llegada.
try {
	$cerrojo = [IO.File]::Open((Join-Path $Destino ".cerrojo"), "OpenOrCreate", "ReadWrite", "None")
} catch {
	Log "Ya hay otra recogida en marcha."
	exit 1
}
if (Test-Path -LiteralPath $llegada) { Remove-Item -Recurse -Force -LiteralPath $llegada }
New-Item -ItemType Directory -Force $llegada | Out-Null

# Primer alias que responde.
$hostOk = $null
$remote = @()
foreach ($h in $Hosts) {
	$out = Remoto $h "ls -1 $remoteDir 2>/dev/null; echo fin"
	if ($out -contains "fin") {
		$hostOk = $h
		$remote = @($out | Where-Object { $_ -match $reCopia -or $_ -match '^homeserver-\d{8}-\d{4}\.indice\.json$' })
		break
	}
}
if (-not $hostOk) {
	Log "El móvil no responde por ningún camino ($($Hosts -join ', ')); se reintentará."
	Recordatorios
	exit 1
}

$fallos = 0
$nuevas = 0
$copias = @($remote | Where-Object { $_ -match $reCopia } | Sort-Object)
# Las que se borrarían nada más llegar no se traen: se repetiría en cada vuelta.
$keep = Conservar @($copias + @((Locales) | ForEach-Object { $_.Name }))
$pendientes = @($copias | Where-Object { $keep.ContainsKey($_) -and -not (Test-Path -LiteralPath (Join-Path $Destino $_)) })
foreach ($f in $pendientes) {
	$libre = (Get-Item -LiteralPath $Destino).PSDrive.Free / 1GB
	if ($libre -lt $MinLibreGB) {
		$fallos++
		Log ("No se trae {0}: al disco del PC le quedan {1:N1} GB." -f $f, $libre)
		Recordar "disco" 1 "No se pueden recoger las copias: al disco del PC le queda poco sitio."
		break
	}
	try {
		$nombreIndice = RutaIndice $f
		$indice = $null
		if ($remote -contains $nombreIndice) {
			Traer @($nombreIndice)
			$indice = LeerIndice (Join-Path $llegada $nombreIndice)
			if (-not $indice) { throw "no ha llegado su índice" }
			if ($indice.archivo -ne $f) { throw "su índice es de otra copia" }
			$faltan = Faltan $indice
			if ($faltan.Count -gt 0) {
				$mal = TraerObjetos $faltan
				if ($mal -gt 0) { throw "no han llegado bien $mal de sus libros" }
			}
			foreach ($o in $indice.objetos) {
				if ((Suma (Join-Path $objetos $o.nombre)) -ne $o.sha256) {
					# Fuera: en la próxima vuelta se vuelve a traer.
					Remove-Item -Force -LiteralPath (Join-Path $objetos $o.nombre)
					throw "un libro que ya estaba en el PC está dañado"
				}
			}
		}
		Traer @($f)
		$local = Suma (Join-Path $llegada $f)
		$enElMovil = Remoto $hostOk "sha256sum $remoteDir/$f"
		if (-not $local -or -not $enElMovil -or ($enElMovil[0] -split "\s")[0] -ne $local) { throw "no es igual que la del móvil" }
		if ($indice -and $indice.sha256 -ne $local) { throw "no es la que dice su índice" }
		if ($Clave) {
			Push-Location (Join-Path $PSScriptRoot "..\..")
			try {
				$ErrorActionPreference = "Continue"
				& go run ./cmd/copias verificar -clave $Clave -objetos $objetos (Join-Path $llegada $f) 2>$null | Out-Null
				if ($LASTEXITCODE -ne 0) { throw "no se abre con la clave" }
			} finally {
				$ErrorActionPreference = "Stop"
				Pop-Location
			}
		}
		# El índice, antes que la copia: una copia sin índice pasa por una de las de antes.
		if ($indice) { Move-Item -Force -LiteralPath (Join-Path $llegada $nombreIndice) (Join-Path $Destino $nombreIndice) }
		Move-Item -Force -LiteralPath (Join-Path $llegada $f) (Join-Path $Destino $f)
		$nuevas++
	} catch {
		$fallos++
		Log "No se da por buena ${f}: $($_.Exception.Message)."
	}
}

$keep = Conservar @((Locales) | ForEach-Object { $_.Name })
foreach ($c in (Locales)) {
	if (-not $keep.ContainsKey($c.Name)) {
		Remove-Item -LiteralPath $c.FullName
		Remove-Item -LiteralPath (RutaIndice $c.FullName) -ErrorAction SilentlyContinue
	}
}

# Los libros: los que necesita alguna de las que quedan. Si falta alguno, se
# intenta traer; si algún índice no se entiende, no se borra ninguno.
$necesarios = @{}
$podar = $true
foreach ($c in (Locales)) {
	try {
		$indice = LeerIndice (RutaIndice $c.FullName)
	} catch {
		$podar = $false
		$fallos++
		Log "Índice dañado: $(RutaIndice $c.Name)."
		continue
	}
	if (-not $indice) { continue }
	foreach ($o in $indice.objetos) { $necesarios[$o.nombre] = $true }
	$faltan = Faltan $indice
	if ($faltan.Count -gt 0) {
		$mal = TraerObjetos $faltan
		if ($mal -gt 0) {
			$fallos++
			Log "A $($c.Name) le faltan $mal libros en el PC, y el móvil no los tiene."
		}
	}
}
$podados = 0
if ($podar) {
	foreach ($o in (Get-ChildItem -LiteralPath $objetos)) {
		if ($o.Name -match $reObjeto -and -not $necesarios.ContainsKey($o.Name)) {
			Remove-Item -LiteralPath $o.FullName
			$podados++
		}
	}
}

# La marca, solo si la última del móvil está aquí, comprobada y con sus libros. Que
# falle una de antes no la quita: lo que cuenta es poder volver a lo de anoche. Sin
# copias en el móvil no hay nada que marcar.
$fechadas = @($copias | Where-Object { ConFechaBuena $_ })
if ($fechadas.Count -gt 0) {
	$ultima = $fechadas[-1]
	$buena = Test-Path -LiteralPath (Join-Path $Destino $ultima)
	if ($buena) {
		try {
			$indice = LeerIndice (Join-Path $Destino (RutaIndice $ultima))
			$buena = -not $indice -or (Faltan $indice).Count -eq 0
		} catch { $buena = $false }
	}
	if ($buena -and -not (Remoto $hostOk "echo $ultima > $remoteDir/.recogida && echo hecho")) {
		$fallos++
		Log "No se ha podido dejar la marca en el móvil."
	}
}
Remove-Item -Recurse -Force -LiteralPath $llegada

# El registro no crece sin fin.
$lines = @(Get-Content -LiteralPath $log -Encoding UTF8 -ErrorAction SilentlyContinue)
if ($lines.Count -gt 500) { $lines | Select-Object -Last 300 | Set-Content -LiteralPath $log -Encoding UTF8 }

Log "Recogida por ${hostOk}: $nuevas nuevas, $fallos fallos, $($keep.Count) guardadas en el PC y $($necesarios.Count) libros ($podados borrados)."
Recordatorios
$cerrojo.Close()
if ($fallos -gt 0) { exit 1 }
