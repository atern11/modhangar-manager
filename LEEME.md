# Modhangar Manager

Gestor de mods para DCS World, para Windows. Hecho en Go con Wails (una sola .exe; usa el WebView2 que trae Windows).

- `core/`: el motor. No sabe nada de la ventana. `go test ./core` prueba conflictos, cortes a medias y actualizaciones de DCS.
- `core/skins.go`: las skins. Cada carpeta o zip con description.lua dentro de `Liveries/<avión>` es una; se activan sueltas partiendo la capa de su mod, y las puestas a mano pasan a «Mis skins» al apagarlas.
- `core/logs.go`: lee los registros de DCS (dcs.log y los zip de cada cierre) y dice qué tienen contra cada mod.
- `core/hunt.go`: la búsqueda del mod que falla, por mitades. Los puestos a mano se apartan cambiando de nombre su carpeta. Mientras dura, no se puede cambiar nada más.
- `core/profiles.go`: perfiles, con las skins de cada pack y las puestas a mano.
- `core/thumbs.go` y `core/dds.go`: miniaturas de las skins (DDS, TGA, BMP, PNG, JPG), guardadas en `thumbs/` junto a los datos.
- `app.go`: lo que la ventana puede pedir. `main_windows.go`: el programa de Windows.
- `main_dev.go`: solo para probar la ventana en un navegador fuera de Windows (`PORT`, `MODHANGAR_MANAGER_DATA`).
- `frontend/`: la ventana, sin dependencias. Textos en `text.js`, en español e inglés.
  La cola de instalación (`add`, `runQueue`) está en `app.js`: lo claro entra solo y lo que necesita respuesta se deja para el final.
- `core/hangar.go`: el enlace de «Mi hangar» de la web (`h=mod@versión,…`), igual que `src/lib/hangarlink.ts` del repo de la web. La app abre `/hangar/#h=…&a=1` y la web abre `modhangar://hangar?h=…`, que la app registra en HKCU (se quita en Ajustes). Si ya está abierta, el enlace le llega por `link.txt`. `hangarSite` en `app.go` dice a qué web va: ahora la de pruebas; cambiarlo a https://modhangar.com cuando se publique allí.
- `core/sets.go`: modo online (apaga lo que puede fallar en la comprobación de un servidor y lo recuerda en `state.Online`; qué mods son lo decide `onlineRisk` en app.go, con el campo `integrity` de la ficha o porque cambian la carpeta del juego) y grupos de mods.
- `core/ovgme.go`: lista los mods de las carpetas de OvGME y los trae con enlaces duros (en el mismo disco no ocupan el doble) o copiándolos. Nunca escribe en lo de OvGME.
- `core/space.go`: qué ocupa cada cosa y qué sobra. Solo manda a la papelera lo marcado como seguro.
- `core/setups.go`: los mods con su propio instalador (PoBIT, Typhoon…). Se guarda el programa en `Instaladores/`, junto a los mods; se hace una «foto» de DCS (tamaño y fecha) antes de abrirlo y se compara al acabar. Qué mods son está en `ownInstaller`, en `core/catalog.go`. Desde la 0.7.0, antes de abrirlo se copian los archivos que puede cambiar (`likely`: el avión del mod, los .lua del juego y lo aprendido otras veces) a `_antes`, dentro de las copias. Si al acabar se tiene el original de todo, `capture` lo convierte en un mod normal de la biblioteca, con interruptor. Sin interruptor: ya estaba puesto (`Dirty`), falta algún original, o pisa otro mod activo. `Part`: tenía interruptor y luego cambió algo sin original. `core/originals.go` busca también las copias que guarda el propio instalador (PoBIT: Repository/Backups/GameOriginals, con huellas en su state.json) y da el interruptor sin desinstalar (`GiveSwitch`). Tras un parche de DCS (`stale`) hay que volver a instalarlo con su programa.
- `scripts/licences.sh`: rehace `frontend/licences.txt`, las licencias de lo que la app lleva de otras personas. Pasarlo al cambiar go.mod.
- `core/rising.go`: los mods que suben esta semana (`up` de https://modhangar.com/api/live/summary, guardado en `rising.json`). Si quedan menos de tres, los destacados de la portada (`featured` de mods.json).
- Los enlaces a la web llevan `?from=manager`, para que el panel cuente las visitas que llegan de la app. Un mod mandado desde su ficha llega como `modhangar://hangar?h=<id>`.
- `news.go`: mira cada hora si hay versiones nuevas (mods y app) y avisa una vez de cada una; lo ya dicho se apunta en `news.json`.
- `tray_windows.go`: el icono junto al reloj, su menú, los avisos de Windows y abrir la app al iniciar sesión (`--tray`).
- `core/update.go`: la versión nueva de la app. Pregunta a GitHub por la última publicada, comprueba su huella SHA-256, cambia el .exe y vuelve a abrirse. `appVersion` está en app.go y `productVersion` en wails.json.
- `catalog.json`: copia de https://modhangar.com/api/mods.json para el primer arranque sin conexión.

Compilar: `go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.4` y
`wails build -platform windows/amd64 -s -skipbindings -trimpath`. Sale en `build/bin/`.
Los datos del usuario están en `%APPDATA%\Modhangar Manager`.

Publicar una versión: cambiar `appVersion` y `productVersion`, escribir sus novedades en `CHANGELOG.md`, subirlo a `main` y publicar en la página de GitHub una versión con la etiqueta `vX.Y.Z` (Releases, «Draft a new release»), que lo hace el dueño. GitHub pasa las pruebas, compila y le añade el programa (`.github/workflows/app.yml`), y las apps que ya están instaladas la ofrecen solas.
