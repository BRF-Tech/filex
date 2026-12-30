<!-- Translated from README.md as of a215738b1 (2026-12-28, after v0.75.2). The English README is the source: change it first, then carry the change here. -->

<div align="center">

<img src="docs/logo.png" alt="logotipo de filex" width="96">

# filex

**Gestor de archivos autoalojado y uso compartido con interfaz web, en un solo binario de Go - alternativa de código abierto a Nextcloud, Dropbox y Google Drive.**<br>
Explorador de archivos web para almacenamiento local, S3, SFTP, WebDAV, FTP y SMB: nube privada servida como S3, SFTP, NFS y WebDAV.<br>
SSO/LDAP, multiinquilino, carpetas cifradas, componente web integrable, aplicación de escritorio, servidor MCP.

[![Pruebe la demo en vivo](https://img.shields.io/badge/Try_the_live_demo-f59e0b?style=for-the-badge)](https://demo.filex.sh)
[![Inicio rápido](https://img.shields.io/badge/Quick_start-2f6ceb?style=for-the-badge)](#inicio-rápido)
[![Documentación](https://img.shields.io/badge/Documentation-374151?style=for-the-badge)](https://docs.filex.sh)

[![Release](https://img.shields.io/github/v/release/BRF-Tech/filex?color=2f6ceb)](https://github.com/BRF-Tech/filex/releases)
[![License: MIT](https://img.shields.io/github/license/BRF-Tech/filex?color=22c55e)](LICENSE)
[![BRF-Tech/filex MCP server](https://glama.ai/mcp/servers/BRF-Tech/filex/badges/score.svg)](https://glama.ai/mcp/servers/BRF-Tech/filex)

[English](README.md) · [Türkçe](README.tr.md) · [Deutsch](README.de.md) · **Español** · [Français](README.fr.md) · [简体中文](README.zh-CN.md)

<sub>Esta es una traducción del [README en inglés](README.md); donde los dos difieran, prevalece el texto en inglés. Se tradujo de forma automática y está pendiente de la revisión de un hablante nativo - se agradecen las correcciones. Los documentos a los que enlaza están en inglés.</sub>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://filex.sh/shots/explorer-grid-dark.8dddcb062978.png">
  <img src="https://filex.sh/shots/explorer-grid-light.098656cbc122.png" alt="explorador de filex - cuadrícula de miniaturas" width="900">
</picture>

</div>

<table>
<tr>
<td width="50%" valign="top">

**🗂️ Todos los almacenamientos, un solo árbol**

Monte lado a lado lo que ya tiene, y copie o corte en un almacenamiento y pegue en otro. Apunte `rclone`, `restic`, WinSCP o FileZilla al mismo árbol.

[Almacenamiento y protocolos →](#almacenamiento-y-protocolos)

</td>
<td width="50%" valign="top">

**🔗 Compartir y proteger**

Enlaces con PIN, caducidad y límite de descargas. Papelera, historial de versiones, una vuelta a un momento anterior y carpetas cifradas de extremo a extremo que se abren en cualquier parte.

[Uso compartido y protección →](#uso-compartido-y-protección)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🔑 Sus cuentas, sus roles**

OIDC, LDAP / Active Directory o las cuentas de Windows y Linux del servidor. Roles, grupos, multiinquilino.

[Personas y acceso →](#personas-y-acceso)

</td>
<td width="50%" valign="top">

**💻 Una aplicación de escritorio con sincronización de carpetas en vivo**

Windows, Linux y macOS (Apple Silicon): un cambio en cualquiera de los dos lados llega en aproximadamente un segundo, y usted puede seguir trabajando cuando el servidor no está disponible. En Windows, un almacenamiento puede aparecer en el Explorador de archivos con todos los archivos a la vista, que se descargan al abrirlos.

[Aplicación de escritorio y CLI →](#aplicación-de-escritorio-y-cli)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🧩 Se integra en su producto**

La misma interfaz como componente de Vue 3, componente de React y componente web `<filex-explorer>`.

[Integrarlo en su aplicación →](#integrarlo-en-su-aplicación)

</td>
<td width="50%" valign="top">

**🤖 Aplicaciones y agentes de IA**

Aplicaciones en un entorno aislado - Firma electrónica, Convertir, un reproductor de video, draw.io -, un servidor MCP integrado que un agente puede manejar y un asistente de IA en el explorador que puede funcionar del todo en local.

[Aplicaciones →](#aplicaciones) · [Agentes de IA / MCP →](#agentes-de-ia--mcp)

</td>
</tr>
</table>

<p align="center"><a href="#por-qué-filex">Por qué filex</a> · <a href="#si-viene-de-nextcloud-dropbox-o-google-drive">Si viene de otra herramienta</a> · <a href="#autoalojamiento-con-compose-o-helm">Autoalojamiento</a> · <a href="#funciones">Funciones</a></p>

<br>

# Inicio rápido

> [!TIP]
> **Mírelo antes de instalarlo:** [demo.filex.sh](https://demo.filex.sh) - inicie sesión con
> `demo@demo.com` / `demo` (rol de administrador, el entorno de pruebas se restablece cada noche).

Ejecute su propia instancia, desde la carpeta que quiere servir:

```bash
docker run -p 5212:5212 \
  -e FILEX_DEFAULT_STORAGE_DRIVER=local -e FILEX_DEFAULT_STORAGE_PATH=/srv/files \
  -v filex-data:/data -v "$PWD:/srv/files" \
  ghcr.io/brf-tech/filex:latest
```

Abra http://localhost:5212/admin - la primera ejecución imprime en la consola las
credenciales de administrador y las instrucciones de integración. Esa URL es la del operador;
las personas a las que usted da una cuenta reciben **http://localhost:5212/drive**, el mismo
gestor de archivos sin el panel que lo rodea. Para Word, Excel y PowerPoint, instale la
[aplicación Office editor](#aplicaciones) desde *Admin → Complementos → Aplicaciones*:
los edita en el navegador y no necesita ningún otro contenedor.

<details>
<summary><b>Qué monta ese comando y con qué usuario se ejecuta</b></summary>

Con eso se sirve **la carpeta desde la que lo ejecutó** - abra la interfaz y sus archivos ya
están ahí. `/data` es el directorio propio de filex (base de datos SQLite, índice de
búsqueda, caché de miniaturas), por lo que es un volumen con nombre y no la carpeta en la
que usted deja archivos; los dos están separados a propósito. Apunte `$PWD` a otro lugar, o
agregue después más almacenamientos desde el panel de administración - un bucket con varias
carpetas de nivel superior se puede montar de una sola vez como un almacenamiento por
carpeta (*Almacenamientos → Agregar almacenamiento → Montar varias carpetas a la vez*).

El contenedor se ejecuta como **root** de forma predeterminada, así que lo que escribe en
`/data` pertenece a root; defina `PUID`/`PGID` para ejecutarlo con su propio usuario
([docs/DOCKER.md](docs/DOCKER.md#which-user-the-container-runs-as)).

</details>

<details>
<summary><b>¿Sin Docker? Ejecute el binario</b></summary>

Descargue el archivo comprimido para su plataforma de la
[última versión](https://github.com/BRF-Tech/filex/releases/latest), extráigalo y ejecute
el binario ([docs/INSTALLATION.md](docs/INSTALLATION.md#binary)):

```bash
# Download from https://github.com/BRF-Tech/filex/releases
./filex serve
```

```
═══════════════════════════════════════════════════════════════
  filex · self-hosted file manager
═══════════════════════════════════════════════════════════════
  Listening on:   http://0.0.0.0:5212
  Admin UI:       http://0.0.0.0:5212/admin
  Files UI:       http://0.0.0.0:5212/drive
  Embed JS:       http://0.0.0.0:5212/embed.js

  First run detected. Initial admin user created:
    Email:    admin@local
    Password: <printed once>
  Saved to:  ~/.filex/.first-run.txt (mode 0600, shown ONCE)
  Change at: /admin/dashboard?settings=1
═══════════════════════════════════════════════════════════════
```

</details>

Para un despliegue de verdad hay stacks de Compose y un chart de Helm:
[Autoalojamiento con Compose o Helm](#autoalojamiento-con-compose-o-helm). La imagen está en
[GitHub Packages](https://github.com/BRF-Tech/filex/pkgs/container/filex).

<br>

# Por qué filex

La mayoría de los gestores de archivos autoalojados son o bien **demasiado pequeños** (un
listado de directorio con subidas) o bien **demasiado grandes** (una suite de trabajo en
grupo que se despliega solo por la pestaña de archivos). filex apunta al espacio que queda
entre ambos. El recorrido de abajo tiene ocho partes, cada una con sus capturas de pantalla
plegadas debajo. Cada función al completo, con sus límites y la guía que la documenta, está
en [docs/FEATURES.md](docs/FEATURES.md).

<br>

## El explorador

**Un gestor de archivos que la gente ya sabe usar.**

- Un panel de navegación con **Inicio · Mis archivos · Compartido conmigo · Mis enlaces · Recientes ·
  Destacados · Borradores · Papelera**; vistas de lista, cuadrícula y galería; pestañas, etiquetas,
  colores e iconos de carpeta y una paleta ⌘K. Mantenga un elemento arrastrado sobre una carpeta y
  se abre, así que un solo arrastre baja varias carpetas; en un navegador Chromium (Chrome, Edge),
  arrastre una carpeta o una selección a su escritorio y llega como un solo ZIP.
- Busque en los nombres y en el texto de los archivos - también en los PDF escaneados, con OCR
  opcional - y [guarde una búsqueda](docs/SEARCH.md#saved-searches) en su cuenta: espera en el panel
  de navegación de cada dispositivo y muestra lo que coincide cuando la abre.
- Los avatares de presencia y los cambios en los archivos llegan en vivo, por WebSocket, y varias
  personas pueden [escribir un mismo texto a la vez](docs/E2E-OFFICE.md#texts) en el editor integrado.
- Las [reglas](docs/RULES.md) ponen orden: cuando llega un archivo, o según un horario, lo etiquetan, lo
  copian, lo mueven, lo llevan a la papelera o le avisan.
- Una subida, o una copia entre dos almacenamientos, dice a qué velocidad va y cuánto le
  queda, y una copia o un traslado entre almacenamientos se puede pausar, reanudar o reintentar
  desde el centro de operaciones. Un video que el navegador no puede reproducir lo dice y ofrece la
  aplicación que lo reproduce.
- Componga un tema con sus propios colores y conviértalo en el predeterminado: la página de inicio
  de sesión y cada enlace público también lo usan, y un teléfono instala la aplicación web con el
  nombre y el logotipo de su instancia.
- El inglés y el turco vienen integrados, los demás idiomas se instalan como paquetes, y la interfaz
  se dispone de derecha a izquierda para los idiomas que se leen así.

Todas las funciones del explorador, en detalle: [docs/FEATURES.md → The explorer](docs/FEATURES.md#the-explorer).

<p align="center"><img src="https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png" alt="La interfaz base de filex" width="860"></p>

<details>
<summary><b>Capturas de pantalla del explorador</b> - la interfaz base, la búsqueda, la navegación, las etiquetas, los colores de carpeta, la papelera, la campana, los temas, los enlaces simbólicos, CSV en ONLYOFFICE</summary>

<table>
<tr>
<td width="50%" valign="top">

![La interfaz base de filex](https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png)

<sub>La interfaz base - adonde llega todo el mundo</sub>

</td>
<td width="50%" valign="top">

![Búsqueda en una carpeta](https://filex.sh/shots/driveshell/driveshell-search-1440.46d7ebc14cf7.png)

<sub>Buscar en esta carpeta; `⌘K` / `Ctrl K` pasa la consulta a la paleta</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Panel de navegación](https://filex.sh/shots/sidenav/sidenav-expanded-1440.bb13987c6fab.png)

<sub>Panel de navegación - Inicio, Compartido conmigo, Mis enlaces, Recientes, Destacados, Papelera y los almacenamientos a los que puede acceder</sub>

</td>
<td width="50%" valign="top">

![Contraído a una barra](https://filex.sh/shots/sidenav/sidenav-rail-1440.9269e026d29a.png)

<sub>Contraído a la barra de iconos</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Etiquetas personales y de equipo](https://filex.sh/shots/tags/tags-kinds-1440.60808c86b8b0.png)

<sub>Etiquetas - las suyas, o las de su equipo; una etiqueta abre todos los archivos que la llevan, de todas las carpetas en las que están</sub>

</td>
<td width="50%" valign="top">

![La vista de la papelera](https://filex.sh/shots/sidenav/view-trash-1440.85502b44ac24.png)

<sub>Papelera - qué se eliminó, de dónde vino y cuánto falta para que desaparezca</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Carpetas con sus propios colores y emblemas](https://filex.sh/shots/folderlooks/looks-grid-1440.0a842037fa0b.png)

<sub>Colores y emblemas de carpeta - solo para usted o para el equipo, guardados por filex y dibujados igual en todas las vistas ([Aspecto de las carpetas](docs/thumbnails.md#for-the-person))</sub>

</td>
<td width="50%" valign="top">

![Elegir el color y el emblema de una carpeta](https://filex.sh/shots/folderlooks/look-dialog-1440.126e64eb27c7.png)

<sub>…se eligen en el menú contextual de la carpeta, mediante una aplicación con el permiso `folders:look`</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La campana con su insignia de notificaciones sin leer, abierta](https://filex.sh/shots/signing/bell-badge-1440.930526e7a58d.png)

<sub>La campana - con el número de notificaciones sin leer encima, y cada fila lleva adonde dice</sub>

</td>
<td width="50%" valign="top">

![La lista completa de notificaciones encima del explorador](https://filex.sh/shots/signing/notifications-list-1440.08b49b0974cb.png)

<sub>Todas sus notificaciones, dentro del explorador - para todos, no solo para los administradores</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![El editor de temas](https://filex.sh/shots/appearance/theme-editor-1440.419f2214b784.png)

<sub>Apariencia - componga un tema con sus propios colores, con vista previa mientras escribe</sub>

</td>
<td width="50%" valign="top">

![El explorador con el tema del operador](https://filex.sh/shots/appearance/themed-explorer-1440.e393c1ca900b.png)

<sub>Establecido como predeterminado, es lo que lleva el explorador de todos…</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La página de inicio de sesión con el tema del operador](https://filex.sh/shots/appearance/themed-signin-1440.7f72dd2c2bf3.png)

<sub>…y la página de inicio de sesión, antes de que nadie haya iniciado sesión</sub>

</td>
<td width="50%" valign="top">

![Un enlace simbólico que sale del almacenamiento, con insignia](https://filex.sh/shots/symlinks/symlink-badge-1440.0a5d59ef0b6a.png)

<sub>Un enlace simbólico que filex no seguirá lo dice - en el listado, y con palabras en sus detalles</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Un CSV separado por punto y coma abierto en la hoja de cálculo de ONLYOFFICE](https://filex.sh/shots/csvoffice/csv-view-1440.0c715f301d3f.png)

<sub>Un `.csv` se abre en la hoja de cálculo de ONLYOFFICE cuando hay uno conectado - primero un vistazo, y sin cuadro de diálogo de delimitador: se pasa el propio separador del archivo ([archivos CSV](docs/ONLYOFFICE.md#csv-files))</sub>

</td>
<td width="50%" valign="top">

![El CSV en el editor de ONLYOFFICE, con la nota sobre lo que se conserva al guardar](https://filex.sh/shots/csvoffice/csv-edit-1440.f21057ebf5e3.png)

<sub>…y su editor, que dice lo que se conserva al guardar como CSV; el archivo vuelve como el mismo tipo de CSV, y las celdas que nadie cambió conservan su texto - `007` sigue siendo `007` ([celdas que nadie cambió](docs/ONLYOFFICE.md#cells-nobody-changed-keep-their-text))</sub>

</td>
</tr>
</table>

</details>

<br>

## Almacenamiento y protocolos

**Todos los almacenamientos en un solo árbol, y ese árbol accesible desde cualquier cosa.**

- Monte lado a lado discos locales, S3, FTP, SFTP, WebDAV y recursos compartidos SMB/NAS, y copie o
  corte en uno y pegue en otro; para un almacenamiento que filex no incluye, instale un complemento
  desde el panel de administración o desde el enlace de una tienda de aplicaciones.
- Lo que se escribe sin pasar por filex aparece: una carpeta local se vigila en directo, así que lo
  que el recurso compartido del NAS u otra aplicación escriben allí se lista al abrir su carpeta,
  no en el siguiente escaneo, y cuando el disco está en otra máquina,
  [filex-watch](docs/FILEX-WATCH.md) se ejecuta allí e informa en segundos de las carpetas que cambian.
- Acceda al mismo árbol como **S3**, **SFTP**, **FTPS**, **NFSv3** y **WebDAV**: apunte a él `rclone`,
  `restic`, `aws s3`, WinSCP o FileZilla. Se aplican los mismos permisos de filex (por persona,
  grupo y carpeta), la misma papelera, el mismo historial de versiones y la misma cuota que en
  la interfaz web, y un documento que Excel o Word guarda allí reemplazándolo conserva su
  historial; los bits POSIX y las ACL del disco no se asignan a usuarios de filex. Una clave de API
  limitada a una carpeta mantiene a un cliente - una herramienta de copias de seguridad, la
  sincronización de partidas de un emulador - en esa carpeta en todos ellos, y una clave S3 puede
  mostrar esa carpeta como un bucket entero con nombre propio, para una aplicación que espera un
  bucket para ella sola.
- `filex mount` conecta un servidor remoto por HTTPS corriente: una carpeta en Linux y macOS, una
  letra de unidad en Windows, [sin nada que instalar](docs/CLI.md#how-the-drive-is-attached). Al abrir
  un archivo se abre siempre la versión actual del servidor, un documento que alguien tiene abierto
  allí dice [quién lo está editando](docs/CLI.md#who-is-editing-a-document), y si al guardar hay allí
  una versión más nueva de otra persona, [se conservan las dos](docs/CLI.md#files-other-people-work-on),
  también desde Word y Excel. Una carpeta cifrada de extremo a extremo
  [se abre allí con su contraseña](docs/CLI.md#encrypted-folders-on-the-drive) y se descifra solo en
  su equipo. Siempre puede ver [lo que aún no ha llegado al servidor](docs/CLI.md#is-everything-on-the-server),
  y lo que un fallo interrumpió se puede recuperar.

Todas las funciones de almacenamiento y protocolos, en detalle: [docs/FEATURES.md → Storage and protocols](docs/FEATURES.md#storage-and-protocols).

<p align="center"><img src="https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png" alt="Cómo conectarse" width="860"></p>

<details>
<summary><b>Capturas de pantalla de almacenamiento y protocolos</b> - las guías de conexión, las claves de API, un complemento de almacenamiento y filex-watch</summary>

<table>
<tr>
<td width="50%" valign="top">

![Cómo conectarse](https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png)

<sub>Conexiones - las guías, generadas a partir de *su* despliegue</sub>

</td>
<td width="50%" valign="top">

![Claves de API](https://filex.sh/shots/sidenav/apikeys-minted-1440.5289785272ff.png)

<sub>Claves de API - cree las suyas, en el explorador o en una integración (la sesión o el token de una persona; una integración servida a través de un proxy con un único token compartido de tipo *app* no recibe esta entrada)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Guía de conexión](https://filex.sh/shots/connections-guide.c1e1ebac0b3f.png)

<sub>Acceder a filex desde cualquier cosa - S3, SFTP, FTPS, NFS, WebDAV. Cada comando se genera a partir de *su* despliegue</sub>

</td>
<td width="50%" valign="top">

![Complementos](https://filex.sh/shots/admin-plugins.5cbcbc39bd8c.png)

<sub>Un almacenamiento que filex no incluye - instalado como complemento en **Complementos → Complementos de almacenamiento** y que describe su propio formulario de configuración</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La tarjeta de filex-watch en la página de un almacenamiento: una clave mostrada una sola vez y los comandos que instalan el agente](https://filex.sh/shots/filexwatch/filex-watch-key-1440.64f0c29c10da.png)

<sub>filex-watch - una clave para la máquina dueña del disco de un almacenamiento, mostrada una sola vez, con los comandos que instalan el agente en Linux, Docker, Windows o macOS</sub>

</td>
<td width="50%" valign="top">

![La tarjeta de filex-watch con el agente ya oído: su versión, host, carpeta y último informe](https://filex.sh/shots/filexwatch/filex-watch-1440.7e366ab5405b.png)

<sub>La misma tarjeta cuando el agente informa: lo último que dijo el agente de cada máquina, y cuándo</sub>

</td>
</tr>
</table>

</details>

<br>

## Uso compartido y protección

**Comparta con un enlace que puede limitar y revocar. Deshaga una eliminación o una sobrescritura equivocadas.**

- Enlaces públicos con PIN, caducidad, límite de descargas y, si usted lo pide, un aviso en la
  primera descarga, solicitudes de archivos para lo que tiene que llegar y **accesos de subida**: una
  clave para ShareX, curl o un script que deja archivos en una carpeta y responde a cada uno con un
  enlace. **Mis enlaces** lista cada enlace que usted creó, para copiarlo o revocarlo.
- Comparta una carpeta con una persona o un grupo y aparece en su **Compartido conmigo**, o deles un
  almacenamiento entero desde su sección **Acceso**, en todos los protocolos a la vez; si la
  carpeta se renombra, se mueve o se elimina, el acceso va con ella. Para
  ello el almacenamiento necesita activado el **Control de acceso por elemento (RBAC)**: uno
  nuevo empieza con él activado, y uno creado por una versión anterior conserva lo que tenía.
- Las eliminaciones se pueden deshacer y las escrituras guardan instantáneas, ambas dentro del
  almacenamiento que usted ya montó. Durante [30 días](docs/TRASH-VERSIONING.md#the-protection-period)
  nada de lo eliminado o sobrescrito desaparece para siempre, vacíe quien vacíe la papelera, y un
  administrador puede devolver una carpeta o un almacenamiento entero
  [a un momento anterior](docs/ADMIN-PANEL.md#rewind).
- Cada archivo tiene un [SHA-256](docs/UPLOADS.md#checksums), registrado mientras se escribe, y una
  subida que llega dañada se rechaza antes de reemplazar nada.
- Carpetas cifradas de extremo a extremo: se cifran en su propio dispositivo, y el servidor nunca
  recibe una clave. Se abren en el navegador, en la aplicación de escritorio y como una unidad en
  Windows, macOS y Linux, y varias personas pueden escribir allí juntas un mismo texto. Una aplicación que usted permita edita un archivo así en su navegador, que lo
  descifra para la aplicación y cifra lo que esta guarda. Análisis opcional con ClamAV de cada
  archivo que se escribe y una
  [comprobación opcional de archivos dañados en el disco](docs/PROTECTION.md#damaged-file-check).

Todas las funciones de uso compartido y protección, en detalle: [docs/FEATURES.md → Sharing and protection](docs/FEATURES.md#sharing-and-protection).

<p align="center"><img src="https://filex.sh/shots/public-share.10cfbdafd520.png" alt="Un enlace compartido público, tal como lo ve quien lo recibe" width="860"></p>

<details>
<summary><b>Capturas de pantalla de uso compartido y protección</b> - el cuadro de diálogo Compartir, lo que ve quien lo recibe, Mis enlaces, quién puede cifrar, accesos de subida, plantillas de correos y páginas, el registro de actividad de archivos</summary>

<table>
<tr>
<td width="50%" valign="top">

![Cuadro de diálogo Compartir](https://filex.sh/shots/share-modal.9ef8dfe4f3f5.png)

<sub>Uso compartido - PIN, caducidad, límite de descargas, `curl` de una línea</sub>

</td>
<td width="50%" valign="top">

![Visor de Markdown](https://filex.sh/shots/viewer-markdown.1789ecdcfbc5.png)

<sub>Visor de Markdown</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Un enlace compartido público, tal como lo ve quien lo recibe](https://filex.sh/shots/public-share.10cfbdafd520.png)

<sub>…y lo que abre la persona que está al otro lado. filex tiene UNA sola pantalla hacia el exterior - un archivo compartido, una carpeta, una solicitud de archivos, la página de firma de una aplicación y el PIN que va delante de cualquiera de ellos son todos esta página, con el nombre de su instancia</sub>

</td>
<td width="50%" valign="top">

![Mis enlaces con el menú Acciones de una fila abierto](https://filex.sh/shots/signing/my-shares-1440.6f8676cbb555.png)

<sub>Mis enlaces - los enlaces que usted creó, y sus PIN cuando necesite pasarle uno a alguien</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin → Enlaces compartidos, con el menú Acciones de una fila abierto](https://filex.sh/shots/signing/admin-table-actions-1440.a22ecff8e208.png)

<sub>Cada tabla de administración - un único menú **Acciones** fijado por fila, el mismo menú que abre el ⋮ del explorador</sub>

</td>
<td width="50%" valign="top">

![Admin → Cifrado: la política de aprobación y tres solicitudes en espera](https://filex.sh/shots/encryption/admin-encryption-1440.05d9aab27f49.png)

<sub>Quién puede cifrar - desactivado, solo administradores, todas las personas cuyo rol lo permita, o tras la aprobación de un administrador; las solicitudes en espera, con quién las hizo y por qué ([quién puede cifrar](docs/E2E-ENCRYPTION.md#who-may-encrypt))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La solicitud de una carpeta cifrada, con su motivo](https://filex.sh/shots/encryption/request-new-folder.e74894fba30f.png)

<sub>…y el lado de la persona: la solicitud que abre el cuadro de diálogo Nueva carpeta - una sola carpeta cifrada nueva, pedida a un administrador con un motivo</sub>

</td>
<td width="50%" valign="top">

![La clave de un acceso de subida, mostrada una sola vez, con los ajustes de ShareX para descargar y la línea de curl](https://filex.sh/shots/uploaders/uploaders-key-dark-1440.7fa96222d424.png)

<sub>Accesos de subida - una clave para ShareX, curl o un script, mostrada una sola vez: el archivo de ajustes de ShareX se genera por usted, y cada subida responde con un enlace público o privado y un enlace de eliminación ([docs/UPLOADERS.md](docs/UPLOADERS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin, Configuración, Plantillas: el código fuente del correo para compartir en el editor de código y la vista previa generada por el servidor](https://filex.sh/shots/templates/templates-editor-dark-1440.2406b310bff8.png)

<sub>Plantillas - cada correo que envía filex y cada página que abre un enlace es HTML y CSS que usted puede reescribir, con vista previa en vivo y un correo de prueba; el administrador de un inquilino reescribe las de su propio inquilino, y una plantilla editada se ejecuta en un entorno aislado y no lleva scripts ([docs/TEMPLATES.md](docs/TEMPLATES.md))</sub>

</td>
<td width="50%" valign="top">

![Admin → Actividad de archivos: una carpeta creada; archivos creados, renombrados, descargados con una clave de API, escritos por WebDAV y movidos a la papelera](https://filex.sh/shots/fileactivity/file-activity-1440.4f616063df39.png)

<sub>Actividad de archivos - una fila por cada archivo creado, modificado, movido, eliminado o descargado y por cada acceso dado o retirado, en todos los protocolos, con quién, la clave o el enlace que se usó y desde dónde; se filtra, se exporta como CSV, y el administrador de un inquilino lee las filas de su inquilino ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md#file-activity))</sub>

</td>
</tr>
</table>

</details>

<br>

## Personas y acceso

**Las cuentas que la gente ya tiene, y un rol para cada persona.**

- Inicie sesión con una contraseña local, OIDC, LDAP / Active Directory, un proxy de autenticación o
  la cuenta de Windows o Linux del equipo en el que se ejecuta filex. Una cuenta nueva empieza
  con el rol, los grupos, el almacenamiento y la cuota que usted elija, o con una carpeta propia; el
  registro en la página de inicio de sesión sigue desactivado hasta que usted lo abra, y
  entonces pide su aprobación y una confirmación por correo electrónico.
- Cada persona tiene un solo rol - Administrador, Usuario, Lector o uno propio - formado por permisos
  con nombre. Los grupos llevan acceso a carpetas, hasta un almacenamiento entero, y un rol, pueden
  seguir los grupos de su directorio, y las excepciones por persona prevalecen sobre el rol.
- Adivinar una contraseña es lento: las contraseñas incorrectas se contabilizan por cuenta y por
  dirección, por igual en el formulario web, WebDAV, FTPS y SFTP; una verificación contra bots
  (Cloudflare Turnstile o reCAPTCHA) puede proteger el inicio de sesión, el PIN de un enlace y
  la subida a una solicitud de archivos. Se le avisa cuando un teléfono, un equipo o una aplicación
  se conecta a su cuenta, y una dirección de correo nueva solo cuenta cuando
  [su titular la ha confirmado](docs/SSO.md#changing-an-email-address).
- Multiinquilino por diseño, tras un solo interruptor: cada inquilino tiene sus propios proveedores
  de inicio de sesión, su propio dominio y certificado y una [cuota de almacenamiento](docs/QUOTAS.md)
  para todas sus cuentas juntas, recibe su primer administrador desde su página del panel y se
  gestiona a sí mismo: agrega solo personas de los
  [dominios de correo que usted permita](docs/TENANT-ADMIN.md#allowed-email-domains), si indica
  alguno, y da a las aplicaciones que usted instala
  [ajustes propios](docs/MULTI-TENANCY.md#apps-in-a-tenant), o desactiva una.
  Desactivado, ninguna pantalla muestra un inquilino.

Todas las funciones de personas y acceso, en detalle: [docs/FEATURES.md → People and access](docs/FEATURES.md#people-and-access).

<p align="center"><img src="https://filex.sh/shots/roles/roles-list-1440.915c7afc5f69.png" alt="Admin → Roles: los roles integrados y dos personalizados" width="860"></p>

<details>
<summary><b>Capturas de pantalla de personas y acceso</b> - roles, grupos, seguridad del inicio de sesión, una cuenta bloqueada, protección contra bots, el panel de administración y su menú</summary>

<table>
<tr>
<td width="50%" valign="top">

![Admin → Roles: los roles integrados y dos personalizados](https://filex.sh/shots/roles/roles-list-1440.915c7afc5f69.png)

<sub>Roles - Administrador, Usuario, Lector y sus propios roles: quién tiene cada uno, qué permite, dónde difiere según la carpeta, sus límites ([docs/PERMISSIONS.md](docs/PERMISSIONS.md))</sub>

</td>
<td width="50%" valign="top">

![Admin → Grupos](https://filex.sh/shots/groups/groups-list-1440.8e0f1942b237.png)

<sub>Grupos - conjuntos de personas con nombre, con acceso a carpetas y un rol; miembros agregados a mano o sincronizados con los grupos que trae un inicio de sesión ([docs/GROUPS.md](docs/GROUPS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Compartir una carpeta con un grupo](https://filex.sh/shots/groups/share-group-1440.31c2a81e1eeb.png)

<sub>Compartir una carpeta con un grupo, junto a personas - Propietario se pide en el cuadro de diálogo, no se concede con un clic</sub>

</td>
<td width="50%" valign="top">

![Admin → Seguridad de acceso](https://filex.sh/shots/loginsecurity/login-security-1440.41a6ca41ee53.png)

<sub>Seguridad del inicio de sesión - el límite de intentos y las direcciones permitidas, que nunca se cuentan; los proxies de confianza, los bloqueos y el registro de inicios de sesión siguen en la misma página ([límites de intentos de inicio de sesión](docs/CONFIGURATION.md#sign-in-attempt-limits))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![El formulario de inicio de sesión de una cuenta bloqueada](https://filex.sh/shots/loginsecurity/login-locked-1440.48bebf57190f.png)

<sub>…y lo que dice el formulario de inicio de sesión de una cuenta bloqueada, con el tiempo restante del bloqueo en su botón</sub>

</td>
<td width="50%" valign="top">

![Panel principal de administración](https://filex.sh/shots/admin-dashboard.931353a02c7c.png)

<sub>Panel de administración</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin → Protección contra bots, con el tema oscuro](https://filex.sh/shots/botprotection/bot-protection-dark-1440.6c9826826cee.png)

<sub>Protección contra bots - Cloudflare Turnstile o Google reCAPTCHA, sus claves y los formularios que protege; si no se llega al proveedor, el navegador hace en su lugar una breve prueba de trabajo ([docs/BOT-PROTECTION.md](docs/BOT-PROTECTION.md))</sub>

</td>
<td width="50%" valign="top">

![El formulario de inicio de sesión con la verificación sobre su botón](https://filex.sh/shots/botprotection/login-captcha-dark-1440.96975b6129b8.png)

<sub>…y el formulario de inicio de sesión, con la verificación sobre su botón</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Página de inicio de la demo](https://filex.sh/shots/demo-landing.43f697a7238b.png)

<sub>Página de inicio de la demo</sub>

</td>
<td width="50%" valign="top">

![El panel Configuración del menú de administración, abierto encima de Admin → Configuración → General](https://filex.sh/shots/megamenu/settings-panel-1440.e2ff1c07905c.png)

<sub>El menú de administración - todas las páginas en cuatro paneles, **Archivos y almacenamiento**, **Personas**, **Configuración** (General, Seguridad y datos, Procesamiento de archivos e integraciones) y **Mantenimiento y registros**, con una línea breve debajo de cada una; un teléfono recibe las mismas páginas en un panel deslizante ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md))</sub>

</td>
</tr>
</table>

</details>

<br>

## Aplicación de escritorio y CLI

**Las carpetas de su equipo se mantienen sincronizadas con el servidor, en vivo.**

- Una aplicación para Windows, Linux y macOS (Apple Silicon): el mismo explorador en una ventana, con
  varias cuentas o inquilinos lado a lado.
- Haga clic con el botón derecho en una carpeta → **Mantener en este equipo** y se mantiene
  sincronizada con el servidor en ambos sentidos, en aproximadamente un segundo; **Sincronizar esta
  carpeta…** hace lo mismo en una carpeta que usted elija, y **Sincronizar este archivo…** sincroniza
  un solo archivo, como uno de ajustes, en el lugar que le corresponde. Todo lo demás queda solo en
  línea en la ventana. Cuando el servidor no está disponible, la ventana
  [abre lo que este equipo conserva](docs/DESKTOP.md#without-the-server), y ahí puede
  agregar, renombrar, mover y eliminar; se envía cuando el servidor vuelve.
- En Windows, **Archivos a petición** (Files On-Demand): un almacenamiento aparece en el Explorador
  de archivos con todos los archivos a la vista y ninguno descargado hasta que usted lo abre;
  *Mantener siempre en este dispositivo* y *Liberar espacio* funcionan como en OneDrive
  ([cómo](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)). En los tres sistemas la
  aplicación puede conectar el servidor [como una unidad](docs/DESKTOP.md#mounting-the-server-as-a-drive),
  y muestra lo que aún se está subiendo.
- Inicia sesión a través de su navegador, así que SSO y MFA se comportan como en la web, y abre
  documentos de Office de su propio disco en el editor que ejecuta su servidor, y cualquier tipo de
  archivo que abra una aplicación de uno de sus servidores.
- **Send to filex** (Enviar a filex), en el menú contextual de su gestor de archivos, sube archivos y
  carpetas a la carpeta que usted elija ([dónde está](docs/DESKTOP.md#send-to-filex-from-your-file-manager)).
- Los equipos sin interfaz gráfica tienen el mismo motor: `filex sync` y `filex client`.

**Instálela** desde Microsoft Store (Windows 10/11) o Snap Store (Ubuntu y otras distribuciones de
Linux con snapd):

<p>
<a href="https://apps.microsoft.com/detail/9PKXDJLVZWXW"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/ms-store-light.svg"><img src="docs/badges/ms-store-dark.svg" alt="Descargar de Microsoft Store" height="52"></picture></a>&nbsp;&nbsp;&nbsp;
<a href="https://snapcraft.io/filex-app"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/snap-store-white.svg"><img src="docs/badges/snap-store-black.svg" alt="Obténgalo en la Snap Store" height="52"></picture></a>
</p>

o con un gestor de paquetes:

```bash
brew install brf-tech/filex/filex-app       # macOS 13+ (Apple Silicon), Homebrew tap BRF-Tech/homebrew-filex
sudo snap install filex-app                 # the same snap as the badge above
winget install BRFTech.filex-app            # Windows 10/11, x64 and arm64: the installer from the release
```

**Android** - [filex para Android](https://github.com/BRF-Tech/filex-mobile) (beta): su servidor en su teléfono, con bloqueo por huella dactilar, archivos sin conexión y «Share to filex». Se instala con Obtainium o con el APK. Las versiones posteriores a la 0.2.0-beta.2 pueden iniciar sesión escaneando un código que muestra su filex.

<details>
<summary><b>Más sobre la instalación, y la CLI</b> - la versión de la Store, winget, las descargas de cada versión, Linux, arm64, los comandos del cliente</summary>

La versión de la Store (*filex File Manager*) es la única copia para Windows con firma de
código - Microsoft la firma - y la Store la mantiene actualizada.
`winget install BRFTech.filex-app` instala en su lugar el instalador de Windows de la
versión, que luego se actualiza solo.
El instalador, el `.exe` portátil, el AppImage, el `.deb`, el `.rpm` y el `.dmg` se
adjuntan a la [última versión](https://github.com/BRF-Tech/filex/releases/latest) -
todavía sin firma de código, así que es de esperar un aviso de SmartScreen con el
instalador de Windows. Detalles: [docs/DESKTOP.md](docs/DESKTOP.md). Solo la CLI:
`brew install brf-tech/filex/filex`, o `winget install BRFTech.filex` en Windows
([docs/CLI.md](docs/CLI.md)).

En Linux el `.deb` y el `.rpm` no necesitan nada; en Ubuntu 23.10 y posteriores un AppImage
necesita, una sola vez, un perfil de AppArmor
([AppImage on recent Ubuntu](docs/DESKTOP.md#appimage-on-recent-ubuntu)), y el Snap se ejecuta
dentro del confinamiento estricto del snap
([The snap and the sandbox](docs/DESKTOP.md#the-snap-and-the-sandbox)). Cada versión se compila
también para arm64: el servidor, las imágenes y la aplicación de escritorio en Linux, Windows on Arm
y Apple Silicon ([docs/INSTALLATION.md → ARM (arm64)](docs/INSTALLATION.md#arm-arm64)). Todo lo que
hace la aplicación: [docs/FEATURES.md → Desktop app, phone and CLI](docs/FEATURES.md#desktop-app-phone-and-cli).

El mismo binario es también un cliente para servidores, scripts y equipos sin interfaz
gráfica:

```bash
filex client login --url https://files.example.com
filex client upload build/report.pdf docs://ci-artifacts/
filex client mv docs://ci-artifacts/report.pdf archive://2026/   # across storages, waits for the job
filex client run convert convert docs://data/table.csv --param target=xlsx

filex sync add ~/Documents/work docs://work   # the engine the desktop app uses
filex sync run --watch 30s
```

Véanse [docs/CLI.md](docs/CLI.md) y [docs/SYNC.md](docs/SYNC.md). Para un servidor con un certificado
autofirmado, `filex client login --insecure-skip-tls-verify` guarda esa opción solo para esa
dirección, y la aplicación de escritorio la tiene en **Advanced** (Avanzado) al iniciar sesión: no es
seguro, así que confiar en el certificado es la mejor opción
([A server with a self-signed certificate](docs/CLI.md#a-server-with-a-self-signed-certificate)).
Un servidor sin HTTPS se acepta, aparte de `localhost`, solo en una dirección IPv4 privada que usted
mismo escribe (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` o la compartida `100.64.0.0/10` que usa
Tailscale), y solo después de que haya leído la advertencia y haya aceptado: HTTP sin más no cifra
ni sus archivos ni su inicio de sesión ([docs/DESKTOP.md → Signing in](docs/DESKTOP.md#signing-in)).

</details>

<br>

## Integrarlo en su aplicación

**Un gestor de archivos de verdad dentro de su propio producto.**

La misma interfaz se distribuye como un componente de Vue 3, un componente de React y un componente
web `<filex-explorer>` independiente del framework, respaldada por su propio servidor filex. Un
token restringido la limita a una carpeta por inquilino, y eso lo impone el backend, no el widget.
El componente web ocupa dos líneas:

```html
<script type="module" src="https://cdn.jsdelivr.net/npm/@brftech/filex/dist/filex.js"></script>
<filex-explorer api-base="http://localhost:5212" sidenav connections ui-profile="simple"></filex-explorer>
```

<p align="center"><img src="https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png" alt="Componente web integrado" width="860"></p>

<details>
<summary><b>Vue 3 y React</b> - los otros dos envoltorios, y dónde están los detalles</summary>

### Vue 3
```bash
pnpm add @brftech/filex-core
```
```vue
<script setup>
import { FileExplorer } from '@brftech/filex-core';
import '@brftech/filex-core/style.css';
</script>
<template>
  <FileExplorer :config="{ apiBase: 'http://localhost:5212', auth: { kind: 'bearer', token: '…' } }" />
</template>
```

### React
```bash
pnpm add @brftech/filex-react
```
```jsx
import { FileManager } from '@brftech/filex-react';
<FileManager config={{ apiBase: 'http://localhost:5212' }} onError={(e) => console.error(e)} />
```

Estilos, bundlers, los atributos `sidenav` / `connections` / `ui-profile`, un explorador que
[llena su página](docs/INTEGRATION.md#size-and-frame) y le indica si es claro u oscuro, el idioma que
habla una integración (el de su visitante, con un ajuste de Idioma propio), los tokens restringidos
para hosts multiinquilino, una cookie de sesión desde otro origen, la impresión desde una
aplicación, el inicio de sesión único dentro del marco de su página, una aplicación suya que conecta
la clave propia de una persona con **Permitir**, y las descargas, el menú de compartir, las subidas y
el botón Atrás propios de un contenedor
([los hooks que usa la aplicación de Android](docs/INTEGRATION.md#4i-a-shell-around-the-explorer-download-share-and-back)):
[docs/INTEGRATION.md](docs/INTEGRATION.md), resumido en
[docs/FEATURES.md → Embedding](docs/FEATURES.md#embedding). ⚠ Mantenga los paquetes y el
servidor en la misma versión ([docs/API.md](docs/API.md)).

<table>
<tr>
<td width="50%" valign="top">

![Compartido conmigo](https://filex.sh/shots/sidenav/view-shared-1440.701985f25b9e.png)

<sub>Compartido conmigo - carpetas a las que otras personas le dieron acceso, sin instrucciones de montaje</sub>

</td>
<td width="50%" valign="top">

![Componente web integrado](https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png)

<sub>Integrado en la página de otro producto</sub>

</td>
</tr>
</table>

</details>

<br>

## Aplicaciones

**Cosas nuevas que hacer con los archivos, exactamente con los permisos que usted aprobó.**

Una aplicación es un módulo de WebAssembly que se ejecuta dentro de filex en un entorno aislado, una
interfaz propia en un marco aislado, o ambas cosas. Se instala desde el enlace de una tienda o desde
su dirección de GitHub, usted lee cada permiso que pide, y nada se actualiza solo. Las personas de
su filex pueden explorar una tienda de confianza en su pantalla **Tienda de aplicaciones** y pedirle
una aplicación o un complemento de almacenamiento. La tienda de referencia,
[filex Apps](https://apps.filex.sh), también es de código abierto
([BRF-Tech/filex-apps](https://github.com/BRF-Tech/filex-apps)): cualquiera puede llevar una tienda
propia. Siete aplicaciones se distribuyen como repositorios públicos:

| Aplicación | Qué agrega |
|---|---|
| [Firma electrónica](https://github.com/BRF-Tech/filex-sign) | Firme un PDF, o pida a otras personas que lo firmen: las personas de este filex firman dentro de él, cualquier otra persona mediante un enlace privado, detrás de un PIN de forma predeterminada |
| [Convertir](https://github.com/BRF-Tech/filex-convert) | **Convertir…** en cualquier archivo o selección: imágenes, video, audio, documentos, libros electrónicos, archivos comprimidos, datos, subtítulos y fuentes |
| [Office editor](https://github.com/BRF-Tech/filex-office-editor) | Documentos de Word, Excel y PowerPoint en el editor de ONLYOFFICE, en el navegador y sin Document Server; sus versiones 0.2.0 y 0.3.0, hechas para filex 0.56, añaden las carpetas cifradas y varias personas a la vez; su 0.4.0, hecha para filex 0.57, abre todos los tipos que abre un Document Server (`.doc`, `.xls`, `.ppt`, `.csv`...) y trae un motor de ofimática que filex ejecuta en el servidor para las miniaturas y las conversiones de documentos de oficina ([docs/OFFICE-EDITOR.md](docs/OFFICE-EDITOR.md), [docs/ONLYOFFICE.md](docs/ONLYOFFICE.md#the-office-engine-without-a-document-server)) |
| [filextext](https://github.com/BRF-Tech/filextext-app) | Un espacio de trabajo de texto cifrado de extremo a extremo en un único archivo `.fxtxt` |
| [draw.io](https://github.com/BRF-Tech/filex-drawio) | El editor de diagramas draw.io, en archivos `.drawio` y `.dio` |
| [Reproductor de video](https://github.com/BRF-Tech/filex-video) | Reproduce videos, también los que el navegador no puede (el HEVC 4:2:2 de 10 bits de una cámara, ProRes, MXF, AVCHD, AVI, WMV): tal como son, o convertidos por el ffmpeg del servidor mientras los ve, en la tarjeta gráfica cuando la hay ([Instalación con GPU](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| [Folder colors](https://github.com/BRF-Tech/filex-folder-colors) | **Folder color…** en una o varias carpetas: un color y un icono (uno de filex o un SVG propio), solo para usted o para todos los que ven la carpeta; filex lo guarda y lo dibuja igual en todas las vistas |

Una aplicación que usted permita puede editar un archivo **junto con** otras personas - el relé de
filex pone sus cambios en un solo orden sin leerlos, y quien solo puede leer lo sigue en vivo - y
puede abrir un archivo de una **carpeta cifrada**, que su navegador descifra para ella y vuelve a
cifrar antes de guardarlo.

Una aplicación puede **transmitir** un video con el que se abrió, tal como es o convertido por
el ffmpeg del servidor mientras se reproduce, y donde usted lo permita, su visor abre un archivo
compartido directamente en la **página del enlace**, para quien tenga el enlace, con todas las
reglas del enlace en vigor
([docs/APP-PLUGINS.md → A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063),
[para autores de aplicaciones](docs/APP-PLUGINS-API.md#streaming-media-mediastream-063)).

Una aplicación también puede pedir que se la configure una vez antes de ejecutarse - sus
propias preguntas, las direcciones en las que responde, quién puede usarla -, guardar un pequeño
almacén de datos propio junto a la base de datos de filex y responder en direcciones públicas
propias. Una aplicación con el rol de **acortador de enlaces** acorta los enlaces: **Obtener
enlace corto** en el diálogo de compartir, en las solicitudes de archivos, en Mis enlaces y en
cada subida de un acceso de subida, con un código propio cuando la aplicación lo permite
([docs/APP-PLUGINS.md → Short links](docs/APP-PLUGINS.md#short-links),
[para autores de aplicaciones](docs/APP-PLUGINS-API.md#public-routes-060)).

Un paquete de idioma también es una aplicación: el español, el alemán y el francés se distribuyen
como ejemplos.

Instale una en pocos minutos: [docs/APP-PLUGINS.md → Install one](docs/APP-PLUGINS.md#install-one). Todas las funciones de las aplicaciones, en detalle: [docs/FEATURES.md → Apps](docs/FEATURES.md#apps).

<p align="center"><img src="https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png" alt="Colocación de los recuadros en el documento" width="860"></p>

<details>
<summary><b>Capturas de pantalla de las aplicaciones</b> - una solicitud de firma de principio a fin, instalar una aplicación, el convertidor, una aplicación con interfaz propia, la edición conjunta, el archivo de una carpeta cifrada en una aplicación, un paquete de idioma, Aplicaciones predeterminadas, instalar desde una tienda, configurar una aplicación, enlaces cortos</summary>

Dana pide a un colega del mismo filex y a un socio externo que firmen un acuerdo. La
aplicación es [Firma electrónica](https://github.com/BRF-Tech/filex-sign); cada pantalla
la genera filex, y el enlace que recibe el socio es un enlace compartido corriente.

<table>
<tr>
<td width="50%" valign="top">

![Definición de los recuadros de una solicitud de firma](https://filex.sh/shots/signing/sign-define-1440.63ea72b13724.png)

<sub>Definir los recuadros - dé un nombre a cada uno y diga de quién es; el documento viene después</sub>

</td>
<td width="50%" valign="top">

![Colocación de los recuadros en el documento](https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png)

<sub>Colocarlos - elija un recuadro, toque la página donde va</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La página de PIN del firmante externo](https://filex.sh/shots/signing/sign-outside-pin-1440.79823cf0f827.png)

<sub>El enlace del socio - la única pantalla pública de filex, con el nombre de su instancia, detrás de un PIN</sub>

</td>
<td width="50%" valign="top">

![El firmante externo completando sus recuadros](https://filex.sh/shots/signing/sign-outside-fill-1440.ab00273c647a.png)

<sub>…y lo que abre: solo los recuadros del propio socio - aquí, un nombre escrito con la fuente que eligió el solicitante (dibujar y subir son las otras dos opciones)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![El documento bloqueado, con su panel Firmas abierto](https://filex.sh/shots/signing/sign-status-1440.311048b75a03.png)

<sub>Mientras está en curso - el documento congelado para todos y, en sus detalles, quién ha firmado</sub>

</td>
<td width="50%" valign="top">

![La revisión de permisos del asistente de instalación](https://filex.sh/shots/apps/apps-install-review-1440.ede02e8b845f.png)

<sub>Instalar una aplicación - cada permiso que pide, en lenguaje claro, antes de que se ejecute nada</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![El detalle de una aplicación instalada](https://filex.sh/shots/apps/apps-detail-1440.a774b7cc60dd.png)

<sub>Una aplicación instalada - de dónde vino, su huella digital y cada permiso que tiene, en lenguaje claro (su configuración y sus acciones vienen después, más abajo en la página)</sub>

</td>
<td width="50%" valign="top">

![El asistente del convertidor](https://filex.sh/shots/apps/convert-wizard-1440.231ada006fd6.png)

<sub>El convertidor, otra aplicación - cada destino bajo su categoría, tres pasos</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La revisión de instalación de una aplicación con interfaz propia](https://filex.sh/shots/apps/app-interface-review-1440.970f87ce958a.png)

<sub>Una aplicación que trae su propia interfaz - la revisión muestra la huella digital del paquete, cada dirección fuera de él (una en vivo es un permiso, en amarillo) y lo que un navegador no puede prometer</sub>

</td>
<td width="50%" valign="top">

![La interfaz propia de una aplicación abierta como visor de un archivo](https://filex.sh/shots/apps/app-interface-viewer-1440.519b23618156.png)

<sub>…y esa interfaz abierta en un archivo de su propio tipo, donde estaría la vista previa de filex. Lee y guarda el archivo a través de filex, en un marco aislado (una pequeña aplicación de ejemplo, escrita para estas imágenes)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Dos personas en un documento: una edita, la otra observa](https://filex.sh/shots/officeapp/coedit-watcher-1280.904b31e20f36.png)

<sub>Edición conjunta - Dana escribe, y Sam, que solo puede leer, ve llegar cada cambio y su cursor a través del relé de filex ([Edición conjunta](docs/APP-PLUGINS-API.md#editing-together-coedit-056); una aplicación de ejemplo escrita para estas imágenes)</sub>

</td>
<td width="50%" valign="top">

![Un archivo de una carpeta cifrada abierto en una aplicación, descifrado por el navegador](https://filex.sh/shots/e2eapp/app-encrypted-folder-1280.68d1b5691059.png)

<sub>Un archivo de una carpeta cifrada de extremo a extremo en una aplicación que usted permitió - su navegador lo descifra para la aplicación y cifra lo que se guarda, y el servidor sigue guardando solo texto cifrado (la misma aplicación de ejemplo; [Editar en una aplicación](docs/E2E-ENCRYPTION.md#editing-in-an-app))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![La lista Aplicaciones, con un paquete de idioma entre las aplicaciones](https://filex.sh/shots/langpack/apps-list-1440.f0f81d66c181.png)

<sub>Todas las aplicaciones de la instancia, y un **paquete de idioma** entre ellas - un manifiesto sin nada que se ejecute, que dice cuánto de este filex traduce y cuyo idioma se va con él</sub>

</td>
<td width="50%" valign="top">

![Complementos → Aplicaciones predeterminadas](https://filex.sh/shots/defaultapps/default-apps-1440.e2d12479bc23.png)

<sub>Aplicaciones predeterminadas - cada tipo de archivo gestionado por algo además de filex: quién lo abre y quién genera su miniatura, en el orden que usted establezca ([Aplicaciones predeterminadas](docs/APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Carpetas mostradas con sus archivos más recientes](https://filex.sh/shots/thumbnails/folders-grid-1440.72da5981bb84.png)

<sub>Vistas previas de carpetas - cada carpeta mostrada con los tres últimos archivos que entraron en ella; los SVG los genera el motor integrado de filex ([docs/thumbnails.md](docs/thumbnails.md#folder-previews))</sub>

</td>
<td width="50%" valign="top">

![La revisión de instalación abierta desde el enlace de una tienda](https://filex.sh/shots/store/store-review-1440.711d77a0ed6c.png)

<sub>Instalar desde una tienda - la misma revisión, marcada **De la tienda**, con la clave de licencia de la aplicación de pago mostrada por sus primeros caracteres ([Installing from a store](docs/APP-PLUGINS.md#installing-from-a-store))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![El primer enlace de una tienda: ¿confiar en ella?](https://filex.sh/shots/store/store-trust-1440.ab4b9e896eff.png)

<sub>El primer enlace de una tienda - su dirección y las huellas digitales de sus claves, para compararlas antes de confiar en ella ([Tiendas de confianza](docs/APP-PLUGINS.md#trusted-stores))</sub>

</td>
<td width="50%" valign="top">

![Una aplicación de pago retenida, con la franja en una página de administración](https://filex.sh/shots/store/store-license-held-1440.feb1dcaa0495.png)

<sub>Una licencia que la tienda revocó - la aplicación retenida, *Sin licencia*, sin quitar nada, y una franja en cada página de administración ([Aplicaciones de pago](docs/APP-PLUGINS.md#paid-apps))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Configurar una aplicación: las direcciones en las que responde, una bajo la dirección de este filex y un host propio](https://filex.sh/shots/shortlinks/setup-addresses-1440.39c565a62d2a.png)

<sub>Configurar una aplicación - una aplicación que responde en direcciones propias no ejecuta nada hasta que termina su asistente: sus propias preguntas, dónde responde, quién puede usarla ([Configurar una aplicación](docs/APP-PLUGINS.md#setting-an-app-up))</sub>

</td>
<td width="50%" valign="top">

![El cuadro de diálogo Compartir después de Obtener enlace corto: la dirección corta va primero, el enlace completo queda a una copia](https://filex.sh/shots/shortlinks/share-short-dark-1440.677b087da655.png)

<sub>Enlaces cortos - una aplicación con el rol de acortador de enlaces pone **Obtener enlace corto** en el cuadro de diálogo Compartir, en las solicitudes de archivos, en Mis enlaces y en los accesos de subida ([Enlaces cortos](docs/APP-PLUGINS.md#short-links))</sub>

</td>
</tr>
</table>

</details>

<br>

## Agentes de IA / MCP

**Un agente trabaja en la carpeta que usted le dio, y en ninguna otra.**

- Un **servidor MCP** nativo en `/api/ai/mcp`, y una superficie REST en `/api/ai` descrita en un
  archivo OpenAPI 3.1. Un cliente que solo acepta una URL se conecta con **OAuth**: la persona
  inicia sesión en filex en el navegador - con el proveedor de identidad que haya detrás - y
  aprueba lo que puede hacer; en una instalación multiinquilino, cada dirección de un
  inquilino es un emisor propio.
- Una clave de API lleva permisos por verbo y se puede restringir a una sola carpeta, y nada de lo
  que entrega puede ser más amplio que la propia clave.
- Un archivo grande pasa por un **ticket de subida**: una URL de corta duración y de un solo uso, así
  que sus bytes nunca viajan por el contexto del modelo.
- Un **asistente de IA en el explorador**, desactivado hasta que un administrador lo configura:
  Anthropic, OpenAI o cualquier servidor compatible con OpenAI, o un Ollama local para que nada salga
  de su red. Trabaja como la persona que pregunta, con las mismas herramientas MCP; un cambio lleva
  **Deshacer**, un enlace público o un cambio de acceso espera en una **tarjeta de aprobación**, las
  carpetas cifradas nunca llegan a un modelo y cada contenido de archivo que envía queda en el
  registro de auditoría ([docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md)).
- **Búsqueda por significado y etiquetas sugeridas**, desactivadas hasta que un administrador activa
  cada una: «cuánto debo» encuentra la factura, y las etiquetas de un archivo se proponen, nunca se
  escriben solas. Con un Ollama local, OpenAI o cualquier servidor compatible con OpenAI; la página de
  ajustes dice qué se envía a qué dirección, cada persona encuentra solo lo que puede abrir, y las
  carpetas cifradas nunca se envían ([docs/AI-SEARCH.md](docs/AI-SEARCH.md)).

```bash
# OAuth: the client opens a browser for the sign-in
claude mcp add filex --transport http https://files.example.com/api/ai/mcp

# an API key
claude mcp add filex --transport http https://files.example.com/api/ai/mcp \
  --header "Authorization: Bearer <api-token>"
```

Lo que puede hacer un agente, lo que una clave nunca puede entregar, las carpetas cifradas y los
tickets de subida: [docs/FEATURES.md → AI agents and MCP](docs/FEATURES.md#ai-agents-and-mcp); la
referencia es [docs/MCP.md](docs/MCP.md)
([Connecting with OAuth](docs/MCP.md#connecting-with-oauth-browser-sign-in)), y la del asistente,
[docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md).

<br>

# Si viene de Nextcloud, Dropbox o Google Drive

filex es un gestor de archivos, no una suite de trabajo en grupo. Esto es lo que significa
frente a cuatro productos de los que usted puede venir (File Browser entre ellos):

| Si viene de | Con filex |
|---|---|
| **Nextcloud**<br>Una plataforma de colaboración que usted aloja o contrata a un proveedor: archivos y, alrededor de ellos, calendario, contactos, correo, chat, videollamadas y una suite ofimática en línea. Una aplicación PHP detrás de un servidor web, con una base de datos. | Solo la parte de los archivos.<br>Un binario de Go con SQLite dentro (PostgreSQL o MySQL cuando los quiera).<br>Una aplicación de escritorio con sincronización de carpetas en vivo, enlaces compartidos, SSO y LDAP.<br>Los documentos de Office, en solitario o entre varias personas, en la aplicación de editor ofimático o en el ONLYOFFICE que usted conecte.<br>Cada persona trae sus propios archivos desde el menú Nuevo ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).<br>Sin calendario, contactos, correo, chat ni videollamadas. |
| **Dropbox**, **Google Drive**<br>Servicios alojados: sus archivos viven en los servidores del proveedor, bajo su cuota y sus condiciones. | Su propio servidor y el almacenamiento que ya tiene: un disco, un recurso compartido de un NAS, un bucket S3.<br>Lo de todos los días, en su sitio: una interfaz web, enlaces compartidos con PIN y caducidad, solicitudes de archivos, papelera e historial de versiones.<br>Una aplicación de escritorio que mantiene sincronizadas las carpetas que usted elija, también sin conexión.<br>Guías paso a paso para traer sus archivos ([Move to filex](docs/MIGRATE.md)). |
| **File Browser**<br>Un binario que pone una interfaz web sobre un directorio que usted le indica, con cuentas de usuario (cada una con su propio ámbito y sus interruptores de permisos), reglas de permitir y denegar por ruta y enlaces compartidos con contraseña y caducidad. Su repositorio está archivado, y su [README](https://github.com/filebrowser/filebrowser) dice que no habrá más versiones, correcciones de errores ni correcciones de seguridad. | El mismo arranque con un solo comando.<br>Varios almacenamientos lado a lado.<br>Roles y grupos además del acceso por carpeta; inicio de sesión único con OIDC y LDAP integrados.<br>Papelera y versiones, búsqueda de texto completo.<br>El mismo árbol accesible como S3, SFTP, FTPS, NFSv3 y WebDAV. |

**Lo que filex no tiene**, venga de donde venga:

- **Una aplicación para iOS.** En un iPhone o un iPad, filex es la aplicación web, que se
  ofrece para instalarse como una
  ([On a phone or a tablet](docs/DESKTOP.md#on-a-phone-or-a-tablet-the-web-app)) pero
  necesita conexión para mostrar los archivos; con ella cerrada, las notificaciones llegan
  como Web Push una vez que usted las activa para el dispositivo. Android tiene una aplicación propia, en beta: [filex para Android](https://github.com/BRF-Tech/filex-mobile).
- **Archivos de marcador de posición en Finder.** En macOS (y Linux) la aplicación de
  escritorio copia las carpetas que usted mantiene en el equipo, y todo lo demás queda en
  línea, en su propia ventana
  ([docs/DESKTOP.md](docs/DESKTOP.md#keeping-folders-on-this-computer)); el Explorador de archivos de
  Windows sí los tiene ([Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)).
- **Un editor ofimático integrado en el binario.** Los documentos de Office se editan - en
  solitario o entre varias personas - con la aplicación de editor ofimático
  que usted instala
  ([`filex-office-editor`](https://github.com/BRF-Tech/filex-office-editor), el editor de
  ONLYOFFICE en el navegador, sin Document Server), o en un ONLYOFFICE Document Server que
  usted conecte; sin ninguno de los dos se abren en una vista previa de solo lectura
  ([docs/ONLYOFFICE.md](docs/ONLYOFFICE.md)).

<details>
<summary><b>Al mudarse</b> - lo que viene con usted y lo que no</summary>

- Donde los archivos ya están en algún lugar que filex puede montar - una carpeta en un
  disco o un recurso compartido de un NAS, un prefijo en un bucket S3, un servidor SFTP, FTP
  o WebDAV - mudarse es un montaje, no una migración. filex no almacena los archivos por sí
  mismo: apunte un almacenamiento a esa carpeta y ahí están, tal cual.
- Los archivos de una cuenta de Nextcloud los copia la persona a la que pertenecen, desde el menú
  Nuevo ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).
- Los archivos que están en Google Drive, Dropbox, OneDrive o SharePoint se copian con rclone o
  con la descarga del propio servicio: filex no se conecta por sí mismo a esas cuentas. Las
  guías van paso a paso, con una comprobación al final (en inglés:
  [Move to filex](docs/MIGRATE.md), [Google Drive](docs/IMPORT-GOOGLE-DRIVE.md),
  [Dropbox](docs/IMPORT-DROPBOX.md), [OneDrive](docs/IMPORT-ONEDRIVE.md)).
- Solo se mudan los archivos: los enlaces, los permisos y el historial de versiones que
  guardaba el sistema anterior no se importan.
- Lo que filex agrega - la papelera, el historial de versiones, los borradores - está en
  carpetas ocultas en la raíz del almacenamiento, y una carpeta que usted cifra de extremo a
  extremo contiene texto cifrado a partir de entonces
  ([docs/STORAGE.md](docs/STORAGE.md), [docs/TRASH-VERSIONING.md](docs/TRASH-VERSIONING.md)).

</details>

<br>

# Autoalojamiento con Compose o Helm

El `docker run` de arriba basta para probar filex. Para un despliegue de verdad,
hay stacks listos para usar en [`deploy/`](deploy/):

- **[`deploy/compose/`](deploy/compose/)** - Docker Compose:
  - **minimal** - filex + SQLite + disco local (un servicio, cero dependencias).
  - **full** - filex + PostgreSQL + Redis + Caddy (HTTPS automático), más servicios
    adicionales que se pueden activar y desactivar: **Drawio**, un **servidor S3** (Versity S3
    Gateway) y un **ONLYOFFICE Document Server** opcional, fijado a la versión con la que se prueba
    filex. Active o desactive cada uno con un perfil de Compose en `.env`. Los documentos de Office
    no necesitan ninguno (la [aplicación Office editor](#aplicaciones) los edita en el navegador, y
    su motor dibuja sus miniaturas y los convierte en el servidor), y la conversión la hace la
    [aplicación Convertir](#aplicaciones), no un contenedor auxiliar.
- **[`deploy/helm/filex/`](deploy/helm/filex/)** - un chart de Helm para Kubernetes
  (Deployment + PVC + Ingress opcional), publicado con cada versión:
  `helm repo add brf-tech https://helm.brf.sh`, luego `helm install filex brf-tech/filex`
  (o `oci://ghcr.io/brf-tech/charts/filex`). Cada servicio adicional de arriba es un interruptor
  `enabled` en `values.yaml` - incluya PostgreSQL / Redis / un servidor S3, o conecte un ONLYOFFICE
  Document Server / Drawio externo -, cada ajuste de OIDC, LDAP y proxy de cabeceras tiene una clave
  propia ([ajustes de inicio de sesión en el chart](docs/INSTALLATION.md#sign-in-settings-in-the-chart)),
  y un bloque `gpu` entrega la tarjeta gráfica del nodo a las conversiones de las aplicaciones de video
  ([docs/INSTALLATION.md → GPU with Kubernetes](docs/INSTALLATION.md#gpu-with-kubernetes-helm)).

Las instrucciones paso a paso de cada nivel están en
[docs/INSTALLATION.md](docs/INSTALLATION.md). Para probar lo que trae la próxima versión hay una
compilación nocturna de cada cambio que pasó la matriz completa de pruebas en GitHub -
`ghcr.io/brf-tech/filex:nightly`, la aplicación de escritorio en
[filex.sh/nightly](https://filex.sh/nightly/) y el canal `edge` de Snap Store -, sin soporte y no
apta para los datos que quiere conservar
([docs/INSTALLATION.md → Nightly builds](docs/INSTALLATION.md#nightly-builds)).

filex se ejecuta en la raíz de un host propio o bajo una ruta de un host compartido
(`https://example.com/filex/`): un solo ajuste, `FILEX_BASE_PATH`, y un proxy
que pase la ruta completa - ejemplos para Caddy, nginx y Helm en
[docs/DEPLOYMENT.md → Serving filex under a sub-path](docs/DEPLOYMENT.md#serving-filex-under-a-sub-path).

Cuando ya está en marcha, **Admin → Mantenimiento y registros → Diagnóstico**, o
[`filex doctor`](docs/CLI.md#filex-doctor---check-a-local-installation) en el servidor, comprueba el
disco de preparación, las migraciones pendientes, los ajustes que prevalecen sobre la configuración,
los errores de las aplicaciones, el canal de actualizaciones y cada almacenamiento con escritura (se
escribe un objeto diminuto, se vuelve a leer y se elimina, así que no deja nada).

<br>

# Documentación

Las guías se publican como sitio en [docs.filex.sh](https://docs.filex.sh), y el
[índice completo de la documentación](docs/README.md) lista cada página.

Empiece por la [Instalación](docs/INSTALLATION.md), la [Configuración](docs/CONFIGURATION.md), la
[aplicación de escritorio](docs/DESKTOP.md), los [protocolos](docs/PROTOCOLS.md), las
[aplicaciones](docs/APP-PLUGINS.md) y [ONLYOFFICE](docs/ONLYOFFICE.md); una tarjeta gráfica para las
conversiones de las aplicaciones de video está en
[Instalación de GPU (para videos)](docs/INSTALLATION.md#gpu-installation-for-videos).
[Funciones](docs/FEATURES.md) da a cada función una entrada con sus límites y su guía, y las
[preguntas frecuentes](docs/FAQ.md) responden a lo que la gente pregunta, como mantener abiertos los
enlaces compartidos detrás de Cloudflare Access. Si sus archivos están ahora en otro sitio, empiece
por [Move to filex](docs/MIGRATE.md).

<br>

# Funciones

| Área | Lo que obtiene |
|---|---|
| **El explorador** | Un solo diseño en la aplicación de administración, la aplicación de escritorio y cada integración: un panel de navegación, vistas de lista, cuadrícula y galería, pestañas, etiquetas personales y de equipo, colores e iconos de carpeta que pone una aplicación (los suyos o los del equipo), carpetas que se abren mientras se mantiene sobre ellas un elemento arrastrado, una paleta de comandos ⌘K, atajos de teclado reasignables, muchos elementos renombrados con una regla y revertidos con un solo Deshacer, documentos nuevos desde el menú **+ Nuevo**, subidas que dicen a qué velocidad van y cuánto les queda, copias y traslados entre almacenamientos que puede pausar, reanudar o reintentar, una carpeta o una selección arrastrada fuera como un solo ZIP, y temas que compone un operador ([Integración](docs/INTEGRATION.md), [Temas](docs/INTEGRATION.md#themes), [Colores de carpeta](docs/thumbnails.md#design-notes-066-folder-appearance), [Subidas](docs/UPLOADS.md), [Carpetas que se abren al arrastrar](docs/UPLOADS.md#folders-that-open-under-a-drag), [Control de transferencias](docs/BACKEND.md#transfer-controls)) |
| **Almacenamiento** | Discos locales, S3, FTP, SFTP, WebDAV y SMB/NAS montados lado a lado, copiar y mover entre ellos, y un complemento para cualquier otra cosa, desde el panel de administración o una tienda de aplicaciones; un pequeño agente, filex-watch, en el equipo dueño de un disco al que filex llega por la red, para que los cambios hechos allí se vean enseguida; una importación con la que cada persona trae sus propios archivos de Nextcloud, y guías para Google Drive, Dropbox, OneDrive y otros sitios ([Almacenamiento](docs/STORAGE.md), [Complementos de almacenamiento](docs/PLUGINS.md), [filex-watch](docs/FILEX-WATCH.md), [Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md), [Move to filex](docs/MIGRATE.md)) |
| **Reglas** | Cuando llega un archivo a una carpeta, o según un horario: etiquetarlo, copiarlo, moverlo, llevarlo a la papelera o avisarle, con una vista previa antes de guardar; una regla actúa con los permisos de su dueño, una que elimina espera la aprobación de un administrador, y los administradores ven las de todos y pueden desactivarlas ([Reglas](docs/RULES.md)) |
| **Sin navegador** | El mismo árbol servido como S3, SFTP, FTPS, NFSv3 y WebDAV - un movimiento o una eliminación allí es tan seguro junto a un escaneo del almacenamiento como uno en la interfaz web - más `filex mount` por HTTPS, una unidad en Windows, macOS y Linux sin instalar nada, que abre las carpetas cifradas y dice qué no está aún en el servidor ([Protocolos](docs/PROTOCOLS.md), [La unidad](docs/CLI.md#filex-mount---the-server-as-a-folder)) |
| **Inicio de sesión** | OIDC, LDAP / Active Directory, cuentas de Windows y Linux, límites de intentos de inicio de sesión y una verificación contra bots en el inicio de sesión y los formularios públicos - Turnstile o reCAPTCHA, con una prueba de trabajo local cuando el proveedor no responde; una dirección de correo que solo cuenta cuando su titular la ha confirmado, y un aviso a la persona cuando un dispositivo o una aplicación se conecta a su cuenta ([SSO](docs/SSO.md), [LDAP](docs/LDAP.md), [Cuentas del sistema operativo](docs/OS-LOGIN.md), [Protección contra bots](docs/BOT-PROTECTION.md), [Cambiar una dirección de correo](docs/SSO.md#changing-an-email-address)) |
| **Personas y acceso** | Roles y permisos por persona, grupos, acceso por carpeta, con qué empieza una cuenta nueva - su rol, su acceso y su cuota de almacenamiento, para todos o por rol -, registro abierto y multiinquilinato nativo, con una cuota de almacenamiento por inquilino, una página que muestra qué la llena y qué subidas siguen abiertas, sus personas agregadas y trasladadas desde el panel, y los ajustes y el interruptor de una aplicación por inquilino ([Permisos](docs/PERMISSIONS.md), [Grupos](docs/GROUPS.md), [Cuentas nuevas](docs/RBAC.md#what-a-new-account-starts-with), [Cuotas](docs/QUOTAS.md#the-quota-a-new-account-starts-with), [Qué llena una cuota](docs/QUOTAS.md#what-fills-a-quota-and-the-open-uploads), [Multiinquilino](docs/MULTI-TENANCY.md), [Las personas de un inquilino](docs/TENANT-ADMIN.md#a-tenants-people), [Aplicaciones en un inquilino](docs/MULTI-TENANCY.md#apps-in-a-tenant)) |
| **Uso compartido** | Enlaces públicos con PIN, caducidad y límite de descargas, solicitudes de archivos e invitaciones para compartir por correo electrónico ([Uso compartido](docs/SHARING.md)); herramientas de captura de pantalla y scripts que suben un archivo y reciben un enlace ([Accesos de subida](docs/UPLOADERS.md)); enlaces cortos mediante una aplicación ([Enlaces cortos](docs/APP-PLUGINS.md#short-links)); cada correo y cada página pública, una plantilla editable ([Plantillas](docs/TEMPLATES.md)) |
| **Protección** | Papelera e historial de versiones, un periodo de protección de 30 días en el que nada desaparece para siempre, una carpeta o un almacenamiento devuelto a un momento anterior, un SHA-256 para cada archivo y subidas que se rechazan si llegan dañadas, análisis opcional con ClamAV, una comprobación opcional en segundo plano de archivos dañados en el disco, carpetas cifradas de extremo a extremo, replicación a un segundo almacenamiento (con una copia inicial de lo que ya hay), un registro de auditoría y un registro de actividad de archivos - cada operación y descarga en todos los protocolos, con quién y desde dónde, filtrado y exportado como CSV ([Papelera y versiones](docs/TRASH-VERSIONING.md), [Periodo de protección](docs/TRASH-VERSIONING.md#the-protection-period), [Volver atrás](docs/ADMIN-PANEL.md#rewind), [Sumas de comprobación](docs/UPLOADS.md#checksums), [Protección](docs/PROTECTION.md), [Comprobación de archivos dañados](docs/PROTECTION.md#damaged-file-check), [Cifrado E2E](docs/E2E-ENCRYPTION.md), [Replicación](docs/REPLICATION.md), [Registro de auditoría](docs/BACKEND.md#admin-audit-log), [Actividad de archivos](docs/ADMIN-PANEL.md#file-activity)) |
| **Visores y editores** | Imágenes, video, audio, PDF, Markdown, código (Monaco), documentos de Office en la aplicación de editor ofimático o mediante ONLYOFFICE, diagramas de draw.io, diagramas Mermaid dibujados y editados como texto, modelos 3D y archivos comprimidos en ZIP, 7z y TAR; un video que el navegador no puede reproducir lo dice y se abre en la aplicación de reproductor de video, que lo convierte en el servidor; nada de lo que necesita un visor viene de una CDN ([ONLYOFFICE](docs/ONLYOFFICE.md), [Archivos comprimidos](docs/ARCHIVES.md), [Instalación de GPU](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| **Búsqueda y miniaturas** | Búsqueda de texto completo que respeta los permisos, búsquedas guardadas en su cuenta, OCR opcional para PDF escaneados y miniaturas de imágenes, video, PDF, carpetas y documentos de Office - dibujadas en el servidor por el motor de la aplicación de editor ofimático o por un ONLYOFFICE conectado ([Búsqueda](docs/SEARCH.md), [Búsquedas guardadas](docs/SEARCH.md#saved-searches), [OCR](docs/SEARCH.md#scanned-pdf-indexing), [Miniaturas](docs/thumbnails.md)) |
| **Tiempo real** | Presencia y actualizaciones de archivos en vivo por WebSocket, una marca en un documento que alguien tiene abierto por WebDAV o `filex mount`, con quién es, y la edición conjunta: de un texto en el editor integrado o desde el suyo con `filex coedit`, también en carpetas cifradas, y de cualquier archivo que abra una aplicación, a través del relé de filex ([Tiempo real](docs/REALTIME.md), [Quién está editando](docs/CLI.md#who-is-editing-a-document), [Textos](docs/E2E-OFFICE.md#texts), [Edición conjunta en una aplicación](docs/APP-PLUGINS-API.md#editing-together-coedit-056)) |
| **Clientes** | Una aplicación de escritorio que sincroniza carpetas y archivos sueltos, abre y cambia lo que el equipo conserva cuando el servidor no está disponible, conecta el servidor como una unidad, recibe archivos desde **Send to filex** en el gestor de archivos y, en Windows, lleva Archivos a petición al Explorador de archivos; una aplicación web que un teléfono instala con el nombre y el logotipo de su instancia, con filas que se deslizan a un lado para Compartir, Mover y Eliminar; una CLI, integraciones de Vue / React / componente web, una API REST y un servidor MCP ([Escritorio](docs/DESKTOP.md), [Sin el servidor](docs/DESKTOP.md#without-the-server), [Sincronización](docs/SYNC.md), [Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows), [CLI](docs/CLI.md), [Integración](docs/INTEGRATION.md), [MCP](docs/MCP.md)) |
| **Búsqueda con IA** | Búsqueda por significado y etiquetas sugeridas, desactivadas de forma predeterminada, con un Ollama local, OpenAI o un servidor compatible con OpenAI; el índice está en la propia base de datos de filex, sin ninguna extensión de vectores que instalar ([Búsqueda con IA](docs/AI-SEARCH.md)) |
| **Asistente de IA** | Un asistente en el explorador, desactivado hasta que usted lo configura, con Anthropic, OpenAI o un servidor compatible con OpenAI, o un Ollama local; trabaja como la persona que pregunta, con Deshacer para los cambios y tarjetas de aprobación para lo que no se puede deshacer, y nunca envía una carpeta cifrada a un modelo ([Asistente de IA](docs/AI-ASSISTANT.md)) |
| **Aplicaciones e idiomas** | Aplicaciones en un entorno aislado (Firma electrónica, Convertir, Office editor, filextext, draw.io, reproductor de video, Folder colors) que imprimen a través de filex, editan un archivo entre varias personas a través de su relé y abren el archivo de una carpeta cifrada solo cuando usted lo permite, descifrado en su navegador; que transmiten un video que el servidor convierte mientras se reproduce, abren un archivo compartido en la página de su enlace donde usted lo permite y toman fotos con su cámara, que filex abre para ellas; una aplicación configurada una sola vez en un asistente, con datos y direcciones públicas propios; paquetes de idioma para la web, la aplicación de escritorio y la del teléfono, y un diseño de derecha a izquierda ([Aplicaciones](docs/APP-PLUGINS.md), [Configurar una aplicación](docs/APP-PLUGINS.md#setting-an-app-up), [A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063), [Editar en una aplicación](docs/E2E-ENCRYPTION.md#editing-in-an-app), [RTL](docs/RTL.md)) |
| **Ponerlo en marcha** | Un solo binario o un solo contenedor; SQLite, PostgreSQL o MySQL; un panel de administración con una sola búsqueda para cada página, ajuste y registro; webhooks, una campana en la aplicación y Web Push a teléfonos y navegadores, con un resumen opcional; una vista de uso y costo (Backblaze B2 por ahora); comprobación de actualizaciones, con versiones de parche que se instalan solas una vez que usted lo permite; un informe de diagnóstico en el panel de administración o con `filex doctor` ([Bases de datos](docs/DATABASES.md), [Panel de administración](docs/ADMIN-PANEL.md), [Notificaciones](docs/NOTIFICATIONS.md), [Uso](docs/USAGE.md), [Actualizaciones](docs/UPDATES.md), [Diagnóstico](docs/CLI.md#filex-doctor---check-a-local-installation)) |

Cada función como entrada propia - cómo se comporta, sus límites y la página que la documenta:
[docs/FEATURES.md](docs/FEATURES.md).

<br>

# Arquitectura

Véase [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

<details>
<summary><b>Las piezas de un vistazo</b> - controladores, protocolos y paquetes en un solo diagrama</summary>

```
┌─────────────────────────────────────────────────────────────┐
│  filex (Go binary; image ~62 MB slim / ~241 MB full)        │
├─────────────────────────────────────────────────────────────┤
│  HTTP API (chi)  │  Admin UI (Vue 3, embedded)              │
│  Auth Drivers:   │  local · oidc · ldap · proxy-header      │
│                  │  pam · windows (OS accounts)             │
│  Sign-in guard:  │  attempt limits · IP allow-list · realms │
│  Storage Drivers:│  local · s3 · ftp · sftp · webdav · smb  │
│  Served as:      │  s3 · sftp · ftps · nfs · webdav         │
│  DB Drivers:     │  sqlite (default) · mysql · postgres     │
│  Queue Drivers:  │  follows the DB · redis                  │
│  Realtime:       │  WebSocket presence + live updates       │
│  RBAC:           │  roles + groups + grants + share invites │
│  AI / MCP:       │  /api/ai REST + native MCP server        │
│  Sync Worker:    │  etag / size+mtime diff + tombstone      │
│  Replica Layer:  │  primary→replica + rules + reconcile     │
│  Protection:     │  trash + versions + ClamAV (bin/clamd)   │
│  E2E folders:    │  encrypted on the device (server blind)  │
│  Co-editing:     │  sealed relay for apps · watchers        │
│  Notifications:  │  webhook + in-app bell + read/unread     │
│  Search:         │  Bleve (full-text, embedded)             │
│  Thumbnails:     │  image · svg · video · pdf · office      │
│                  │  heic · text · zip · folders · apps      │
│  Plug & Play:    │  OnlyOffice · Drawio · Mermaid           │
│  Apps (wasm):    │  sandboxed · e-Signature · Convert       │
│  Languages:      │  en · tr + language packs · RTL layout   │
│  Appearance:     │  operator themes · instance default      │
└─────────────────────────────────────────────────────────────┘
                          ▲
                          │ HTTP API
       ┌──────────────────┼──────────────────┐
       │                  │                  │
   @brftech/         @brftech/          @brftech/
   filex-core        filex             filex-react
   (Vue 3 SFC)       (Web Component)   (React adapter)
       │                  │                  │
       ▼                  ▼                  ▼
   Vue 3 apps       Any framework      React apps
                    (vanilla, Angular,
                    Svelte, Solid, …)

   Same API, no server plugins:  desktop app (Electron, Windows/Linux/macOS)
                                 CLI client (filex client · filex sync)
```

</details>

<br>

# Cómo se construye filex

filex tiene un solo mantenedor, que lo construye con agentes de programación de IA (Claude
Code). El mantenedor decide qué es filex y cómo funciona: la arquitectura, los modelos de
datos y de seguridad, y cómo se comporta cada función. Los agentes escriben la mayor parte
del código dentro de esa dirección, en lenguajes con los que trabaja el mantenedor. Cerca
del 85 % de los commits del repositorio de desarrollo llevan una línea
`Co-Authored-By: Claude`, así que no se oculta.

Está asistido por IA, pero no es código generado sin revisar:

- Cada cambio pasa por la cadena de pruebas antes de integrarse: pruebas de Go (también con
  el detector de carreras), unos 810 archivos de Vitest, unas 200 especificaciones de
  Playwright en Chromium, Firefox y WebKit, Cypress, y pruebas de base de datos en SQLite,
  PostgreSQL y MySQL. Cada versión se etiqueta solo después de que la matriz completa de
  GitHub y una ejecución de prueba del flujo de publicación pasen sobre el commit exacto.
- Los cambios en el inicio de sesión, los permisos, el uso compartido y el cifrado reciben
  rondas de revisión adicionales, y una prueba en rojo se corrige, no se relaja.
- Los informes de seguridad se tratan abiertamente: véase [SECURITY.md](SECURITY.md) y los
  avisos publicados. Todavía no ha habido una auditoría independiente.
- Los README en alemán, español, francés y chino y los paquetes de idioma alemán, español y
  francés son traducciones automáticas que ningún hablante nativo ha revisado todavía.

# Contribuir

[![CI](https://img.shields.io/github/actions/workflow/status/BRF-Tech/filex/ci.yml?branch=main&label=ci)](https://github.com/BRF-Tech/filex/actions)

Las incidencias y las pull requests son bienvenidas; antes de una pull request de cierto
tamaño, abra una incidencia que diga lo que va a hacer.
[docs/CONTRIBUTING.md](docs/CONTRIBUTING.md) explica el flujo de trabajo, las pruebas que un
cambio tiene que pasar y las reglas de la documentación, y el proyecto sigue el
[Contributor Covenant](CODE_OF_CONDUCT.md). Un problema de seguridad se informa en privado,
como describe [SECURITY.md](SECURITY.md). Lo que cambió en cada versión está en
[CHANGELOG.md](CHANGELOG.md). Cada día a las 10:00, hora de Estambul, se publica una versión
con lo que `main` contiene en ese momento, cuando contiene algo nuevo; una pull request
integrada después del corte sale con la del día siguiente
([Release process](docs/CONTRIBUTING.md#release-process)).

<details>
<summary><b>Desarrollo</b> - compilar desde el código fuente, y qué hay en cada sitio</summary>

Necesita Go 1.26 o posterior, Node.js 20+ y pnpm 9+
([Compilar desde el código fuente](docs/INSTALLATION.md#build-from-source)).

```bash
git clone https://github.com/BRF-Tech/filex.git
cd filex
pnpm install
pnpm run build:all    # builds packages, web, then Go binary
./bin/filex serve
```

Subdirectorios:
- `backend/` - servicio HTTP en Go (cmd/filex, internal/*, db/queries, db/migrations)
- `packages/core` - `@brftech/filex-core` (SFC de Vue 3, fuente de verdad)
- `packages/webcomponent` - `@brftech/filex` (envoltorio de componente web)
- `packages/react` - `@brftech/filex-react` (adaptador de React mediante @lit/react)
- `web/` - interfaz de administración en Vue 3 (integrada en el binario de Go mediante `go:embed`)
- `desktop/` - aplicación de Electron (proceso principal en un bundle, sincronización desde
  la bandeja del sistema, actualización automática)
- `demo/` - demos HTML independientes para cada framework
- `e2e/` - suites de Playwright (web, integraciones, aplicación de escritorio empaquetada) +
  `shots/`, los scripts que ejecuta `pnpm shots` para tomar las capturas de pantalla de
  arriba (publicadas en filex.sh, no guardadas en el repositorio)
- `docker/` - Dockerfiles + compose
- `deploy/` - stacks de Compose listos para usar + chart de Helm (véase [`deploy/`](deploy/))
- `docs/` - documentación en Markdown
- `docs-site/` - sitio de VitePress publicado en [docs.filex.sh](https://docs.filex.sh)

</details>

<br>

# Licencia

MIT - véase [LICENSE](LICENSE).

Las insignias de las tiendas que están en [`docs/badges/`](docs/badges/) son material
gráfico de las propias tiendas, usado sin modificar y no cubierto por esa licencia:
Microsoft y la insignia de la Microsoft Store son marcas comerciales del grupo de compañías
de Microsoft; la insignia de la Snap Store es © Canonical Ltd., bajo licencia
[CC BY-ND 2.0 UK](https://creativecommons.org/licenses/by-nd/2.0/uk/).

Nextcloud, Dropbox, Google Drive, File Browser y ONLYOFFICE son nombres de productos de
terceros, que aquí se usan solo para describirlos. filex no está afiliado a ninguno de
ellos, ni patrocinado ni respaldado por ninguno.
