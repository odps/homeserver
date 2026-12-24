# Crea la tarea programada de Windows que recoge las copias del homeserver: al
# iniciar sesión y cada 4 horas, oculta y sin permisos de administrador. Se puede
# repetir: si ya estaba, la deja como dice este fichero. Solo hay una, siempre con
# el mismo nombre.
#
#   powershell -ExecutionPolicy Bypass -File deploy\pc\instalar-tarea.ps1
#
# Para quitarla: Unregister-ScheduledTask -TaskName "homeserver - recoger copias"
$ErrorActionPreference = "Stop"
$nombre = "homeserver - recoger copias"
$script = Join-Path $PSScriptRoot "recoger-copias.ps1"
if (-not (Test-Path -LiteralPath $script)) { throw "No está $script." }
# Un worktree se borra, y la tarea se quedaría apuntando a nada sin decirlo.
if ($PSScriptRoot -match '\\worktrees\\') { throw "Lánzalo desde el repositorio principal, no desde un worktree: la tarea apunta a este fichero." }

$usuario = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$action = New-ScheduledTaskAction -Execute "powershell.exe" `
	-Argument "-NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$script`""
$triggers = @(
	(New-ScheduledTaskTrigger -AtLogOn -User $usuario),
	(New-ScheduledTaskTrigger -Once -At (Get-Date).Date -RepetitionInterval (New-TimeSpan -Hours 4))
)
# Si el PC estaba apagado a la hora, se lanza en cuanto se pueda; con batería también.
$settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
	-ExecutionTimeLimit (New-TimeSpan -Hours 2) -MultipleInstances IgnoreNew
# En la sesión de quien la instala: usa su clave de SSH y enseña los recordatorios.
$principal = New-ScheduledTaskPrincipal -UserId $usuario -LogonType Interactive -RunLevel Limited
$habia = $null -ne (Get-ScheduledTask -TaskName $nombre -ErrorAction SilentlyContinue)
Register-ScheduledTask -TaskName $nombre -Action $action -Trigger $triggers -Settings $settings -Principal $principal `
	-Description "Trae y comprueba las copias cifradas del homeserver por Tailscale (deploy/pc/recoger-copias.ps1)." -Force | Out-Null
$hecho = if ($habia) { "actualizada" } else { "creada" }
Write-Output "Tarea ${hecho}: se ejecuta al iniciar sesión y cada 4 horas. Para lanzarla ahora: Start-ScheduledTask -TaskName '$nombre'"
