# RTS Launcher

Launcher de Minecraft 1.20.1 Forge. Mods desde `dogmemes/RTS`, carpeta MODSEXTRA, cuenta offline o Microsoft.

## Actualizar el launcher
El launcher instalado mira `latest/version.txt` en este repositorio (o la última Release, la que sea más nueva).
Si hay una versión mayor que la suya, pregunta si quieres actualizar, descarga `latest/RTS Launcher.exe` y se reinicia.

Para publicar una versión: sube `appVersion` en `selfupdate.go`, compila con `build.bat 1.2.0`, copia el `.exe` a `latest/` y escribe `1.2.0` en `latest/version.txt`.

## Compilar
Requiere Go 1.24: `build.bat 1.0.0`
