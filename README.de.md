<!-- Translated from README.md as of a215738b1 (2026-12-28, after v0.75.2). The English README is the source: change it first, then carry the change here. -->

<div align="center">

<img src="docs/logo.png" alt="filex-Logo" width="96">

# filex

**Selbst gehosteter Dateimanager mit Freigaben und Weboberfläche, in einer einzigen Go-Binärdatei - eine Open-Source-Alternative zu Nextcloud, Dropbox und Google Drive.**<br>
Webbasierter Dateibrowser für lokalen, S3-, SFTP-, WebDAV-, FTP- und SMB-Speicher: eine private Cloud, bereitgestellt als S3, SFTP, NFS, WebDAV.<br>
SSO/LDAP, mandantenfähig, verschlüsselte Ordner, einbettbare Webkomponente, Desktop-App, MCP-Server.

[![Live-Demo ausprobieren](https://img.shields.io/badge/Try_the_live_demo-f59e0b?style=for-the-badge)](https://demo.filex.sh)
[![Schnellstart](https://img.shields.io/badge/Quick_start-2f6ceb?style=for-the-badge)](#schnellstart)
[![Dokumentation](https://img.shields.io/badge/Documentation-374151?style=for-the-badge)](https://docs.filex.sh)

[![Release](https://img.shields.io/github/v/release/BRF-Tech/filex?color=2f6ceb)](https://github.com/BRF-Tech/filex/releases)
[![License: MIT](https://img.shields.io/github/license/BRF-Tech/filex?color=22c55e)](LICENSE)
[![BRF-Tech/filex MCP server](https://glama.ai/mcp/servers/BRF-Tech/filex/badges/score.svg)](https://glama.ai/mcp/servers/BRF-Tech/filex)

[English](README.md) · [Türkçe](README.tr.md) · **Deutsch** · [Español](README.es.md) · [Français](README.fr.md) · [简体中文](README.zh-CN.md)

<sub>Dies ist eine Übersetzung der [englischen README](README.md); wo die beiden voneinander abweichen, gilt der englische Text. Sie wurde maschinell übersetzt, eine Durchsicht durch Muttersprachler steht noch aus - Korrekturen sind willkommen. Die Dokumente, auf die sie verweist, sind auf Englisch.</sub>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://filex.sh/shots/explorer-grid-dark.8dddcb062978.png">
  <img src="https://filex.sh/shots/explorer-grid-light.098656cbc122.png" alt="filex-Explorer - Raster mit Vorschaubildern" width="900">
</picture>

</div>

<table>
<tr>
<td width="50%" valign="top">

**🗂️ Jeder Speicher, ein Baum**

Binden Sie nebeneinander ein, was Sie schon haben, und kopieren oder schneiden Sie in einem Speicher aus und fügen Sie in einem anderen ein. Lassen Sie `rclone`, `restic`, WinSCP oder FileZilla auf denselben Baum zeigen.

[Speicher und Protokolle →](#speicher-und-protokolle)

</td>
<td width="50%" valign="top">

**🔗 Teilen und schützen**

Links mit PIN, Ablaufdatum und Download-Limit. Papierkorb, Versionsverlauf, ein Weg zurück zu einem früheren Zeitpunkt und Ende-zu-Ende-verschlüsselte Ordner, die sich überall öffnen lassen.

[Freigaben und Schutz →](#freigaben-und-schutz)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🔑 Ihre Konten, Ihre Rollen**

OIDC, LDAP / Active Directory oder die Windows- und Linux-Konten des Servers. Rollen, Gruppen, mandantenfähig.

[Personen und Zugriff →](#personen-und-zugriff)

</td>
<td width="50%" valign="top">

**💻 Eine Desktop-App mit Live-Ordner-Sync**

Windows, Linux und macOS (Apple Silicon): Eine Änderung auf der einen Seite ist in etwa einer Sekunde auf der anderen, und Sie arbeiten weiter, auch wenn der Server nicht erreichbar ist. Unter Windows kann ein Speicher im Explorer erscheinen: Jede Datei ist aufgelistet und wird beim Öffnen heruntergeladen.

[Desktop-App & CLI →](#desktop-app--cli)

</td>
</tr>
<tr>
<td width="50%" valign="top">

**🧩 Lässt sich in Ihr Produkt einbetten**

Dieselbe Oberfläche als Vue-3-Komponente, als React-Komponente und als Webkomponente `<filex-explorer>`.

[In Ihre Anwendung einbetten →](#in-ihre-anwendung-einbetten)

</td>
<td width="50%" valign="top">

**🤖 Apps und KI-Agenten**

Apps in einer Sandbox - E-Signatur, Konvertieren, ein Videoplayer, draw.io -, ein integrierter MCP-Server, den ein Agent steuern kann, und ein KI-Assistent im Explorer, der vollständig lokal laufen kann.

[Apps →](#apps) · [KI-Agenten / MCP →](#ki-agenten--mcp)

</td>
</tr>
</table>

<p align="center"><a href="#warum-filex">Warum filex</a> · <a href="#umstieg-von-nextcloud-dropbox-oder-google-drive">Umstieg von einem anderen Werkzeug</a> · <a href="#selbst-hosten-mit-compose-oder-helm">Selbst hosten</a> · <a href="#funktionen">Funktionen</a></p>

<br>

# Schnellstart

> [!TIP]
> **Erst ansehen, dann installieren:** [demo.filex.sh](https://demo.filex.sh) - melden Sie sich mit
> `demo@demo.com` / `demo` an (Admin-Rolle, Sandbox wird jede Nacht zurückgesetzt).

Starten Sie Ihre eigene Instanz, aus dem Ordner, den Sie bereitstellen wollen:

```bash
docker run -p 5212:5212 \
  -e FILEX_DEFAULT_STORAGE_DRIVER=local -e FILEX_DEFAULT_STORAGE_PATH=/srv/files \
  -v filex-data:/data -v "$PWD:/srv/files" \
  ghcr.io/brf-tech/filex:latest
```

Öffnen Sie http://localhost:5212/admin - der erste Start gibt Admin-Anmeldedaten und eine
Anleitung zum Einbetten auf der Konsole aus. Diese URL gehört dem Betreiber; die Personen,
denen Sie ein Konto geben, bekommen **http://localhost:5212/drive**, denselben
Dateimanager ohne den Adminbereich darum herum. Für Word, Excel und PowerPoint installieren
Sie unter *Admin → Plug-ins → Apps* die [App „Office editor“](#apps): Sie bearbeitet die
Dokumente im Browser und braucht keinen weiteren Container.

<details>
<summary><b>Was dieser Befehl einbindet und als welcher Benutzer er läuft</b></summary>

Das stellt **den Ordner bereit, in dem Sie es gestartet haben** - öffnen Sie die
Oberfläche, und Ihre Dateien sind schon da. `/data` ist das eigene Verzeichnis von filex
(SQLite-Datenbank, Suchindex, Vorschaubild-Cache), deshalb ist es ein benanntes Volume
und nicht der Ordner, in dem Sie Dateien ablegen; beides ist absichtlich getrennt. Lassen
Sie `$PWD` auf einen anderen Ort zeigen, oder fügen Sie später im Adminbereich weitere
Speicher hinzu - ein Bucket mit mehreren Ordnern der obersten Ebene lässt sich in einem
Schritt als je ein Speicher pro Ordner einbinden
(*Speicher → Speicher hinzufügen → Mehrere Ordner auf einmal einbinden*).

Der Container läuft standardmäßig als **root**, daher gehört alles, was er in `/data`
schreibt, root; setzen Sie `PUID`/`PGID`, damit er als Ihr eigener Benutzer läuft
([docs/DOCKER.md](docs/DOCKER.md#which-user-the-container-runs-as)).

</details>

<details>
<summary><b>Kein Docker? Starten Sie die Binärdatei</b></summary>

Laden Sie das Archiv für Ihre Plattform aus dem
[neuesten Release](https://github.com/BRF-Tech/filex/releases/latest) herunter, entpacken
Sie es und starten Sie die Binärdatei ([docs/INSTALLATION.md](docs/INSTALLATION.md#binary)):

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

Für eine produktive Installation gibt es Compose-Stacks und ein Helm-Chart:
[Selbst hosten mit Compose oder Helm](#selbst-hosten-mit-compose-oder-helm). Das Image liegt auf
[GitHub Packages](https://github.com/BRF-Tech/filex/pkgs/container/filex).

<br>

# Warum filex

Die meisten selbst gehosteten Dateimanager sind entweder **zu klein** (eine
Verzeichnisliste mit Uploads) oder **zu groß** (eine Groupware-Suite, die man wegen des
Datei-Tabs installiert). filex zielt auf die Lücke dazwischen. Der Rundgang unten hat acht
Teile, jeder mit seinen Screenshots darunter eingeklappt. Jede Funktion im Detail, mit
ihren Grenzen und der Anleitung, die sie beschreibt, steht in [docs/FEATURES.md](docs/FEATURES.md).

<br>

## Der Explorer

**Ein Dateimanager, den man schon zu bedienen weiß.**

- Ein Navigationsbereich mit **Start · Meine Dateien · Mit mir geteilt · Meine Freigaben ·
  Zuletzt verwendet · Favoriten · Entwürfe · Papierkorb**; Listen-, Raster- und
  Galerieansicht; Tabs, Tags, Ordnerfarben und -symbole und eine ⌘K-Befehlspalette. Halten
  Sie ein gezogenes Element über einen Ordner, und er öffnet sich, so dass ein einziges
  Ziehen mehrere Ordner tief geht; in einem Chromium-Browser (Chrome, Edge) ziehen Sie einen
  Ordner oder eine Auswahl auf Ihren Desktop, und er kommt als ein ZIP an.
- Durchsuchen Sie Namen und den Text in Dateien - mit optionaler OCR auch gescannte PDFs -
  und [speichern Sie eine Suche](docs/SEARCH.md#saved-searches) in Ihrem Konto: Sie wartet auf
  jedem Gerät im Navigationsbereich und zeigt beim Öffnen, was gerade passt.
- Anwesenheits-Avatare und Dateiänderungen kommen live an, über WebSocket, und mehrere
  Personen können im eingebauten Editor [gleichzeitig an einem Text schreiben](docs/E2E-OFFICE.md#texts).
- [Regeln](docs/RULES.md) räumen auf: Wenn eine Datei ankommt oder nach Zeitplan versehen sie sie mit
  Tags, kopieren, verschieben, legen sie in den Papierkorb oder sagen Ihnen Bescheid.
- Ein Upload oder eine Kopie zwischen zwei Speichern zeigt, wie schnell es geht und wie lange
  es noch dauert, und eine Kopie oder Verschiebung zwischen Speichern lässt sich in den
  Vorgängen anhalten, fortsetzen oder erneut versuchen. Ein Video, das der Browser nicht
  abspielen kann, sagt das und bietet die App an, die es abspielt.
- Stellen Sie ein Design in Ihren eigenen Farben zusammen und machen Sie es zum Standard: Die
  Anmeldeseite und jeder öffentliche Link verwenden es ebenfalls, und ein Smartphone
  installiert die Web-App unter dem Namen und dem Logo Ihrer Instanz.
- Englisch und Türkisch sind eingebaut, weitere Sprachen werden als Pakete installiert, und
  für Sprachen, die so gelesen werden, richtet sich die Oberfläche von rechts nach links aus.

Alle Funktionen des Explorers im Detail: [docs/FEATURES.md → The explorer](docs/FEATURES.md#the-explorer).

<p align="center"><img src="https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png" alt="Die filex-Shell" width="860"></p>

<details>
<summary><b>Screenshots des Explorers</b> - die Shell, die Suche, die Navigation, Tags, Ordnerfarben, der Papierkorb, die Glocke, Designs, Symlinks, CSV in ONLYOFFICE</summary>

<table>
<tr>
<td width="50%" valign="top">

![Die filex-Shell](https://filex.sh/shots/driveshell/driveshell-hero-1440.ad7477ce5a5e.png)

<sub>Die Shell - wo alle landen</sub>

</td>
<td width="50%" valign="top">

![Einen Ordner durchsuchen](https://filex.sh/shots/driveshell/driveshell-search-1440.46d7ebc14cf7.png)

<sub>Diesen Ordner durchsuchen; `⌘K` / `Ctrl K` übergibt die Suchanfrage an die Befehlspalette</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Navigationsbereich](https://filex.sh/shots/sidenav/sidenav-expanded-1440.bb13987c6fab.png)

<sub>Navigationsbereich - Start, Mit mir geteilt, Meine Freigaben, Zuletzt verwendet, Favoriten, Papierkorb und die Speicher, die Sie erreichen können</sub>

</td>
<td width="50%" valign="top">

![Zu einer Leiste eingeklappt](https://filex.sh/shots/sidenav/sidenav-rail-1440.9269e026d29a.png)

<sub>Zur Icon-Leiste eingeklappt</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Persönliche Tags und Team-Tags](https://filex.sh/shots/tags/tags-kinds-1440.60808c86b8b0.png)

<sub>Tags - Ihre eigenen oder die Ihres Teams; ein Tag öffnet alle Dateien, die es tragen, aus allen Ordnern, in denen sie liegen</sub>

</td>
<td width="50%" valign="top">

![Die Ansicht „Papierkorb“](https://filex.sh/shots/sidenav/view-trash-1440.85502b44ac24.png)

<sub>Papierkorb - was gelöscht wurde, woher es kam und wie viel Zeit bleibt, bis es verschwindet</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Ordner in eigenen Farben und mit eigenen Emblemen](https://filex.sh/shots/folderlooks/looks-grid-1440.0a842037fa0b.png)

<sub>Ordnerfarben und -embleme - nur für Sie oder für das Team, von filex aufbewahrt und in jeder Ansicht gleich gezeichnet ([Aussehen von Ordnern](docs/thumbnails.md#for-the-person))</sub>

</td>
<td width="50%" valign="top">

![Farbe und Emblem eines Ordners auswählen](https://filex.sh/shots/folderlooks/look-dialog-1440.126e64eb27c7.png)

<sub>…festgelegt über das Rechtsklickmenü des Ordners, durch eine App mit der Berechtigung `folders:look`</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die Glocke mit ihrem Badge für Ungelesenes, geöffnet](https://filex.sh/shots/signing/bell-badge-1440.930526e7a58d.png)

<sub>Die Glocke - darauf die Zahl der ungelesenen Benachrichtigungen, jede Zeile führt an den Ort, den sie nennt</sub>

</td>
<td width="50%" valign="top">

![Die vollständige Liste der Benachrichtigungen über dem Explorer](https://filex.sh/shots/signing/notifications-list-1440.08b49b0974cb.png)

<sub>Alle Ihre Benachrichtigungen, im Explorer - für alle, nicht nur für Administratoren</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Der Design-Editor](https://filex.sh/shots/appearance/theme-editor-1440.419f2214b784.png)

<sub>Darstellung - stellen Sie ein Design in Ihren eigenen Farben zusammen, mit Vorschau, während Sie tippen</sub>

</td>
<td width="50%" valign="top">

![Der Explorer trägt das Design des Betreibers](https://filex.sh/shots/appearance/themed-explorer-1440.e393c1ca900b.png)

<sub>Ist es als Standard festgelegt, trägt es der Explorer bei allen…</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die Anmeldeseite trägt das Design des Betreibers](https://filex.sh/shots/appearance/themed-signin-1440.7f72dd2c2bf3.png)

<sub>…und die Anmeldeseite, bevor sich irgendjemand angemeldet hat</sub>

</td>
<td width="50%" valign="top">

![Ein Symlink, der den Speicher verlässt, gekennzeichnet](https://filex.sh/shots/symlinks/symlink-badge-1440.0a5d59ef0b6a.png)

<sub>Ein Symlink, dem filex nicht folgt, sagt das - in der Dateiliste und in Worten in seinen Details</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Eine CSV-Datei mit Semikolon als Trennzeichen, in der Tabellenkalkulation von ONLYOFFICE geöffnet](https://filex.sh/shots/csvoffice/csv-view-1440.0c715f301d3f.png)

<sub>Eine `.csv`-Datei öffnet sich in der Tabellenkalkulation von ONLYOFFICE, wenn eines angebunden ist - zuerst zum Ansehen und ohne Dialog für das Trennzeichen: Das eigene Trennzeichen der Datei wird mitgegeben ([CSV-Dateien](docs/ONLYOFFICE.md#csv-files))</sub>

</td>
<td width="50%" valign="top">

![Die CSV-Datei im Editor von ONLYOFFICE, mit dem Hinweis, was beim Speichern erhalten bleibt](https://filex.sh/shots/csvoffice/csv-edit-1440.f21057ebf5e3.png)

<sub>…und ihr Editor, der sagt, was beim Speichern als CSV erhalten bleibt; die Datei geht als dieselbe Art von CSV zurück, und Zellen, die niemand geändert hat, behalten ihren Text - `007` bleibt `007` ([unveränderte Zellen](docs/ONLYOFFICE.md#cells-nobody-changed-keep-their-text))</sub>

</td>
</tr>
</table>

</details>

<br>

## Speicher und Protokolle

**Jeder Speicher in einem Baum, und dieser Baum ist von überall erreichbar.**

- Binden Sie lokale Datenträger, S3, FTP, SFTP, WebDAV und SMB/NAS-Freigaben nebeneinander
  ein, und kopieren oder schneiden Sie in einem aus und fügen Sie in einem anderen ein; für
  einen Speicher, den filex nicht mitliefert, installieren Sie ein Plug-in aus dem Adminbereich
  oder über den Link eines App-Stores.
- Was an filex vorbei geschrieben wird, erscheint: Ein lokaler Ordner wird live überwacht, also
  wird, was die Freigabe des NAS oder eine andere App dort schreibt, beim Öffnen des Ordners
  aufgelistet, nicht erst beim nächsten Scan; liegt die Festplatte auf einem anderen Rechner,
  läuft dort [filex-watch](docs/FILEX-WATCH.md) und meldet geänderte Ordner in Sekunden.
- Erreichen Sie denselben Baum als **S3**, **SFTP**, **FTPS**, **NFSv3** und **WebDAV**:
  Lassen Sie `rclone`, `restic`, `aws s3`, WinSCP oder FileZilla darauf zeigen. Es gelten
  dieselben filex-Berechtigungen (pro Person, Gruppe und Ordner), derselbe Papierkorb,
  dieselbe Versionsgeschichte und dasselbe Kontingent wie in der Weboberfläche, und ein
  Dokument, das Excel oder Word dort durch Ersetzen speichert, behält seine Geschichte; die
  POSIX-Bits und ACLs auf dem Datenträger werden keinen filex-Benutzern zugeordnet. Ein auf
  einen Ordner beschränkter API-Schlüssel hält einen Client - ein Backup-Werkzeug, den
  Spielstand-Sync eines Emulators - über jedes dieser Protokolle in diesem Ordner, und ein
  S3-Schlüssel kann diesen Ordner als ganzen Bucket unter einem eigenen Bucket-Namen zeigen,
  für eine Anwendung, die einen eigenen Bucket erwartet.
- `filex mount` bindet einen entfernten Server über gewöhnliches HTTPS ein: als Ordner unter
  Linux und macOS, als Laufwerksbuchstabe unter Windows, und
  [es muss nichts installiert werden](docs/CLI.md#how-the-drive-is-attached). Eine Datei öffnet
  sich immer in der aktuellen Version des Servers, ein Dokument, das dort jemand geöffnet hat,
  sagt, [wer es bearbeitet](docs/CLI.md#who-is-editing-a-document), und trifft ein Speichern auf
  eine neuere Version von jemand anderem,
  [bleiben beide erhalten](docs/CLI.md#files-other-people-work-on), auch aus Word und Excel. Ein
  Ende-zu-Ende-verschlüsselter Ordner
  [öffnet sich dort mit seinem Passwort](docs/CLI.md#encrypted-folders-on-the-drive) und wird
  nur auf Ihrem Computer entschlüsselt. Sie sehen immer,
  [was noch nicht auf dem Server ist](docs/CLI.md#is-everything-on-the-server), und was ein Absturz
  unterbrochen hat, lässt sich zurückholen.

Alle Funktionen zu Speicher und Protokollen im Detail: [docs/FEATURES.md → Storage and protocols](docs/FEATURES.md#storage-and-protocols).

<p align="center"><img src="https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png" alt="So verbinden Sie sich" width="860"></p>

<details>
<summary><b>Screenshots zu Speicher und Protokollen</b> - die Verbindungsanleitungen, API-Schlüssel, ein Speicher-Plug-in und filex-watch</summary>

<table>
<tr>
<td width="50%" valign="top">

![So verbinden Sie sich](https://filex.sh/shots/sidenav/connect-1440.8f57047b82c6.png)

<sub>Verbindungen - die Anleitungen, aus *Ihrer* Installation erzeugt</sub>

</td>
<td width="50%" valign="top">

![API-Schlüssel](https://filex.sh/shots/sidenav/apikeys-minted-1440.5289785272ff.png)

<sub>API-Schlüssel - erstellen Sie Ihre eigenen, im Explorer oder in einer Einbettung (Sitzung oder Schlüssel einer Person; eine Einbettung, die über einen Proxy mit einem gemeinsamen *App*-Schlüssel läuft, bekommt diesen Eintrag nicht)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Verbindungsanleitung](https://filex.sh/shots/connections-guide.c1e1ebac0b3f.png)

<sub>filex von allem aus erreichen - S3, SFTP, FTPS, NFS, WebDAV. Jeder Befehl wird aus *Ihrer* Installation erzeugt</sub>

</td>
<td width="50%" valign="top">

![Plug-ins](https://filex.sh/shots/admin-plugins.5cbcbc39bd8c.png)

<sub>Ein Speicher, den filex nicht mitliefert - unter **Plug-ins → Speicher-Plug-ins** als Plug-in installiert, das sein eigenes Konfigurationsformular beschreibt</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die filex-watch-Karte auf der Seite eines Speichers: ein nur einmal angezeigter Schlüssel und die Befehle, die den Agenten installieren](https://filex.sh/shots/filexwatch/filex-watch-key-1440.64f0c29c10da.png)

<sub>filex-watch - ein Schlüssel für den Rechner, dem die Festplatte eines Speichers gehört, nur einmal angezeigt, mit den Befehlen, die den Agenten unter Linux, Docker, Windows oder macOS installieren</sub>

</td>
<td width="50%" valign="top">

![Die filex-watch-Karte mit gemeldetem Agenten: Version, Host, Ordner und letzte Meldung](https://filex.sh/shots/filexwatch/filex-watch-1440.7e366ab5405b.png)

<sub>Dieselbe Karte, sobald der Agent meldet: was der Agent jedes Rechners zuletzt gesagt hat, und wann</sub>

</td>
</tr>
</table>

</details>

<br>

## Freigaben und Schutz

**Teilen Sie mit einem Link, den Sie begrenzen und widerrufen können. Machen Sie ein versehentliches Löschen oder Überschreiben rückgängig.**

- Öffentliche Links mit PIN, Ablaufdatum, Download-Limit und, wenn Sie es wünschen, einer
  Benachrichtigung beim ersten Download, Dateianforderungen für das, was hereinkommen soll,
  und **Uploader**: ein Schlüssel für ShareX, curl oder ein Skript, der Dateien in einen
  Ordner legt und jede mit einem Link beantwortet. **Meine Freigaben** listet jeden Link auf,
  den Sie erstellt haben, zum Kopieren oder Widerrufen.
- Teilen Sie einen Ordner mit einer Person oder einer Gruppe, und er erscheint bei ihnen unter
  **Mit mir geteilt**, oder geben Sie ihnen im Abschnitt **Zugriff** eines Speichers den ganzen
  Speicher, über alle Protokolle zugleich; wird der Ordner umbenannt, verschoben oder gelöscht,
  geht der Zugriff mit ihm. Dafür muss beim Speicher die **Zugriffskontrolle pro Element
  (RBAC)** eingeschaltet sein: Ein neuer Speicher beginnt damit, einer aus einer früheren
  Version behält, was er hatte.
- Löschungen sind umkehrbar, und Schreibvorgänge hinterlassen Snapshots, beides in dem
  Speicher, den Sie bereits eingebunden haben. [30 Tage](docs/TRASH-VERSIONING.md#the-protection-period)
  lang geht nichts Gelöschtes oder Überschriebenes endgültig verloren, egal wer den Papierkorb
  leert, und ein Administrator kann einen Ordner oder einen ganzen Speicher
  [auf einen früheren Zeitpunkt zurücksetzen](docs/ADMIN-PANEL.md#rewind).
- Jede Datei hat einen [SHA-256](docs/UPLOADS.md#checksums), der beim Schreiben festgehalten wird,
  und ein beschädigt ankommender Upload wird abgelehnt, bevor er etwas ersetzt.
- Ende-zu-Ende-verschlüsselte Ordner: auf Ihrem eigenen Gerät verschlüsselt, und der Server
  erhält nie einen Schlüssel. Sie öffnen sich im Browser, in der Desktop-App und als Laufwerk
  unter Windows, macOS und Linux, und mehrere Personen schreiben dort gemeinsam an einem Text. Eine App, die Sie zulassen, bearbeitet eine solche
  Datei in Ihrem Browser, der sie für die App entschlüsselt und verschlüsselt, was sie
  speichert. Optionaler ClamAV-Scan jeder geschriebenen Datei und eine optionale
  [Prüfung auf Dateien, die auf dem Datenträger beschädigt wurden](docs/PROTECTION.md#damaged-file-check).

Alle Funktionen zu Freigaben und Schutz im Detail: [docs/FEATURES.md → Sharing and protection](docs/FEATURES.md#sharing-and-protection).

<p align="center"><img src="https://filex.sh/shots/public-share.10cfbdafd520.png" alt="Ein öffentlicher Freigabelink, wie ihn der Empfänger sieht" width="860"></p>

<details>
<summary><b>Screenshots zu Freigaben und Schutz</b> - der Dialog „Teilen“, was der Empfänger sieht, Meine Freigaben, wer verschlüsseln darf, Uploader, Vorlagen für E-Mails und Seiten, das Protokoll der Dateiaktivität</summary>

<table>
<tr>
<td width="50%" valign="top">

![Der Dialog „Teilen“](https://filex.sh/shots/share-modal.9ef8dfe4f3f5.png)

<sub>Freigaben - PIN, Ablaufdatum, Download-Limit, `curl`-Einzeiler</sub>

</td>
<td width="50%" valign="top">

![Markdown-Vorschau](https://filex.sh/shots/viewer-markdown.1789ecdcfbc5.png)

<sub>Markdown-Vorschau</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Ein öffentlicher Freigabelink, wie ihn der Empfänger sieht](https://filex.sh/shots/public-share.10cfbdafd520.png)

<sub>…und was die Person am anderen Ende öffnet. filex hat EINEN Bildschirm nach außen - eine geteilte Datei, ein Ordner, eine Dateianforderung, die Unterschriftsseite einer App und die PIN vor jedem davon sind alle diese Seite, im Namen Ihrer Instanz</sub>

</td>
<td width="50%" valign="top">

![Meine Freigaben, das Menü „Aktionen“ einer Zeile geöffnet](https://filex.sh/shots/signing/my-shares-1440.6f8676cbb555.png)

<sub>Meine Freigaben - die Links, die Sie erstellt haben, und deren PINs, wenn Sie eine weitergeben müssen</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin → Freigaben, das Menü „Aktionen“ einer Zeile geöffnet](https://filex.sh/shots/signing/admin-table-actions-1440.a22ecff8e208.png)

<sub>Jede Tabelle im Adminbereich - ein angeheftetes Menü **Aktionen** pro Zeile, dasselbe Menü, das sich über das ⋮ des Explorers öffnet</sub>

</td>
<td width="50%" valign="top">

![Admin → Verschlüsselung: die Genehmigungsrichtlinie und drei wartende Anfragen](https://filex.sh/shots/encryption/admin-encryption-1440.05d9aab27f49.png)

<sub>Wer verschlüsseln darf - aus, nur Administratoren, alle, deren Rolle es erlaubt, oder nach Genehmigung durch einen Administrator; die wartenden Anfragen, jeweils mit der Angabe, wer gefragt hat und warum ([wer verschlüsseln darf](docs/E2E-ENCRYPTION.md#who-may-encrypt))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die Anfrage nach einem verschlüsselten Ordner, mit Begründung](https://filex.sh/shots/encryption/request-new-folder.e74894fba30f.png)

<sub>…und aus Sicht der Person: die Anfrage, die der Dialog „Neuer Ordner“ öffnet - ein einzelner neuer verschlüsselter Ordner, bei einem Administrator mit Begründung angefragt</sub>

</td>
<td width="50%" valign="top">

![Der Schlüssel eines Uploaders, einmal angezeigt, mit den ShareX-Einstellungen zum Herunterladen und der curl-Zeile](https://filex.sh/shots/uploaders/uploaders-key-dark-1440.7fa96222d424.png)

<sub>Uploader - ein Schlüssel für ShareX, curl oder ein Skript, einmal angezeigt: Die Einstellungsdatei für ShareX wird für Sie erstellt, und jeder Upload antwortet mit einem öffentlichen oder privaten Link und einem Löschlink ([docs/UPLOADERS.md](docs/UPLOADERS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin, Einstellungen, Vorlagen: der Quelltext der Freigabe-E-Mail im Codeeditor und die vom Server gerenderte Vorschau](https://filex.sh/shots/templates/templates-editor-dark-1440.2406b310bff8.png)

<sub>Vorlagen - jede E-Mail, die filex sendet, und jede Seite, die ein Link öffnet, ist HTML und CSS, das Sie umschreiben können, mit Live-Vorschau und Test-E-Mail; der Administrator eines Mandanten schreibt die seines eigenen Mandanten um, und eine bearbeitete Vorlage läuft in einer Sandbox und enthält kein Skript ([docs/TEMPLATES.md](docs/TEMPLATES.md))</sub>

</td>
<td width="50%" valign="top">

![Admin → Dateiaktivität: ein Ordner erstellt, Dateien erstellt, umbenannt, mit einem API-Schlüssel heruntergeladen, über WebDAV geschrieben und in den Papierkorb verschoben](https://filex.sh/shots/fileactivity/file-activity-1440.4f616063df39.png)

<sub>Dateiaktivität - eine Zeile für jede Datei, die erstellt, geändert, verschoben, gelöscht oder heruntergeladen wurde, und für jeden erteilten oder entzogenen Zugriff, über jedes Protokoll, mit der Person, dem Schlüssel oder Link und der Herkunft; gefiltert, als CSV exportiert, und der Administrator eines Mandanten liest die Zeilen seines Mandanten ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md#file-activity))</sub>

</td>
</tr>
</table>

</details>

<br>

## Personen und Zugriff

**Die Konten, die Ihre Leute schon haben, und für jeden genau eine Rolle.**

- Anmeldung mit einem lokalen Passwort, OIDC, LDAP / Active Directory, einem
  authentifizierenden Proxy oder dem Windows- oder Linux-Konto des Rechners, auf dem filex
  läuft. Ein neues Konto beginnt mit der Rolle, den Gruppen, dem Speicher und dem Kontingent,
  die Sie wählen, oder mit einem eigenen Ordner; die Registrierung auf der Anmeldeseite bleibt
  aus, bis Sie sie öffnen, und verlangt dann Ihre Genehmigung und eine Bestätigung per E-Mail.
- Jeder hat genau eine Rolle - Administrator, Benutzer, Betrachter oder eine eigene -,
  aufgebaut aus benannten Berechtigungen. Gruppen bringen Ordnerzugriff, bis hin zu einem
  ganzen Speicher, und eine Rolle mit, können den Gruppen Ihres Verzeichnisses folgen, und
  Ausnahmen pro Person gehen der Rolle vor.
- Passwörter zu erraten dauert lange: Falsche Passwörter werden pro Konto und pro Adresse
  gezählt, im Webformular ebenso wie bei WebDAV, FTPS und SFTP; eine Bot-Prüfung (Cloudflare
  Turnstile oder reCAPTCHA) kann die Anmeldung, die PIN eines Links und den Upload in eine
  Dateianforderung schützen. Sie erfahren es, wenn sich ein Smartphone, ein Computer oder eine App
  mit Ihrem Konto verbindet, und eine neue E-Mail-Adresse gilt erst, wenn
  [ihr Inhaber sie bestätigt hat](docs/SSO.md#changing-an-email-address).
- Von Grund auf mandantenfähig, hinter einem einzigen Schalter: Jeder Mandant hat eigene
  Anmeldeanbieter, eine eigene Domain, ein eigenes Zertifikat und ein
  [Speicherkontingent](docs/QUOTAS.md) für alle seine Konten zusammen, bekommt seinen ersten
  Administrator auf seiner Seite im Adminbereich und verwaltet sich selbst - er fügt nur
  Personen aus den [E-Mail-Domänen hinzu, die Sie erlauben](docs/TENANT-ADMIN.md#allowed-email-domains),
  falls Sie welche angeben, und gibt den Apps, die Sie installieren,
  [eigene Einstellungen](docs/MULTI-TENANCY.md#apps-in-a-tenant) oder schaltet eine ab.
  Ausgeschaltet zeigt keine Seite einen Mandanten.

Alle Funktionen zu Personen und Zugriff im Detail: [docs/FEATURES.md → People and access](docs/FEATURES.md#people-and-access).

<p align="center"><img src="https://filex.sh/shots/roles/roles-list-1440.915c7afc5f69.png" alt="Admin → Rollen: die integrierten Rollen und zwei benutzerdefinierte" width="860"></p>

<details>
<summary><b>Screenshots zu Personen und Zugriff</b> - Rollen, Gruppen, Anmeldesicherheit, ein gesperrtes Konto, Bot-Schutz, der Adminbereich und sein Menü</summary>

<table>
<tr>
<td width="50%" valign="top">

![Admin → Rollen: die integrierten Rollen und zwei benutzerdefinierte](https://filex.sh/shots/roles/roles-list-1440.915c7afc5f69.png)

<sub>Rollen - Administrator, Benutzer, Betrachter und eigene Rollen: wer sie jeweils hat, was sie erlauben, wo sie je nach Ordner abweichen, ihre Einschränkungen ([docs/PERMISSIONS.md](docs/PERMISSIONS.md))</sub>

</td>
<td width="50%" valign="top">

![Admin → Gruppen](https://filex.sh/shots/groups/groups-list-1440.8e0f1942b237.png)

<sub>Gruppen - benannte Mengen von Personen mit Ordnerzugriff und einer Rolle; Mitglieder von Hand oder im Gleichschritt mit den Gruppen, die eine Anmeldung mitbringt ([docs/GROUPS.md](docs/GROUPS.md))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Einen Ordner mit einer Gruppe teilen](https://filex.sh/shots/groups/share-group-1440.31c2a81e1eeb.png)

<sub>Einen Ordner mit einer Gruppe teilen, neben Personen - „Eigentümer“ wird im Dialog erst nach Rückfrage erteilt, nicht per Klick</sub>

</td>
<td width="50%" valign="top">

![Admin → Anmeldesicherheit](https://filex.sh/shots/loginsecurity/login-security-1440.41a6ca41ee53.png)

<sub>Anmeldesicherheit - die Begrenzung der Anmeldeversuche und die erlaubten Adressen, die nie mitgezählt werden; vertrauenswürdige Proxys, die Sperren und das Anmeldeprotokoll folgen auf derselben Seite ([Begrenzung der Anmeldeversuche](docs/CONFIGURATION.md#sign-in-attempt-limits))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Das Anmeldeformular bei einem gesperrten Konto](https://filex.sh/shots/loginsecurity/login-locked-1440.48bebf57190f.png)

<sub>…und was das Anmeldeformular eines gesperrten Kontos sagt, während es die Sperre auf seiner Schaltfläche herunterzählt</sub>

</td>
<td width="50%" valign="top">

![Übersicht im Adminbereich](https://filex.sh/shots/admin-dashboard.931353a02c7c.png)

<sub>Adminbereich</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Admin → Bot-Schutz, im dunklen Design](https://filex.sh/shots/botprotection/bot-protection-dark-1440.6c9826826cee.png)

<sub>Bot-Schutz - Cloudflare Turnstile oder Google reCAPTCHA, die Schlüssel und die Formulare, die er schützt; ist der Anbieter nicht erreichbar, rechnet der Browser stattdessen kurz einen Proof of Work ([docs/BOT-PROTECTION.md](docs/BOT-PROTECTION.md))</sub>

</td>
<td width="50%" valign="top">

![Das Anmeldeformular mit der Bot-Prüfung über der Schaltfläche](https://filex.sh/shots/botprotection/login-captcha-dark-1440.96975b6129b8.png)

<sub>…und das Anmeldeformular mit der Bot-Prüfung über der Schaltfläche</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Startseite der Demo](https://filex.sh/shots/demo-landing.43f697a7238b.png)

<sub>Startseite der Demo</sub>

</td>
<td width="50%" valign="top">

![Der Bereich „Einstellungen“ des Adminmenüs, geöffnet über der Seite Admin → Einstellungen → Allgemein](https://filex.sh/shots/megamenu/settings-panel-1440.e2ff1c07905c.png)

<sub>Das Adminmenü - alle Seiten in vier Bereichen, **Dateien & Speicher**, **Personen**, **Einstellungen** (Allgemein, Sicherheit & Daten, Dateiverarbeitung & Integrationen) und **Wartung & Protokolle**, mit einer kurzen Zeile unter jeder Seite; ein Smartphone bekommt dieselben Seiten in einer ausfahrbaren Leiste ([docs/ADMIN-PANEL.md](docs/ADMIN-PANEL.md))</sub>

</td>
</tr>
</table>

</details>

<br>

## Desktop-App & CLI

**Ordner auf Ihrem Computer bleiben live auf demselben Stand wie der Server.**

- Eine App für Windows, Linux und macOS (Apple Silicon): derselbe Explorer in einem Fenster,
  mit mehreren Konten oder Mandanten nebeneinander.
- Rechtsklick auf einen Ordner → **Auf diesem Computer behalten**, und er bleibt in beiden
  Richtungen auf demselben Stand wie der Server, in etwa einer Sekunde; **Diesen Ordner
  synchronisieren…** macht dasselbe in einen Ordner Ihrer Wahl, und **Diese Datei
  synchronisieren…** hält eine einzelne Datei, etwa eine Einstellungsdatei, dort aktuell, wo
  sie hingehört. Alles andere bleibt im Fenster nur online. Ist der Server nicht erreichbar,
  öffnet das Fenster, [was dieser Computer behält](docs/DESKTOP.md#without-the-server); dort
  können Sie hinzufügen, umbenennen, verschieben und löschen, und es wird gesendet, sobald der
  Server wieder da ist.
- Unter Windows **Dateien bei Bedarf** (Files On-Demand): Ein Speicher erscheint im Explorer,
  jede Datei ist aufgelistet, und keine wird heruntergeladen, bis Sie sie öffnen; *Immer auf
  diesem Gerät behalten* und *Speicherplatz freigeben* funktionieren wie bei OneDrive
  ([so geht es](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)). Auf
  allen drei Systemen kann die App den Server
  [als Laufwerk](docs/DESKTOP.md#mounting-the-server-as-a-drive) einbinden, und sie zeigt, was noch
  hochgeladen wird.
- Sie meldet sich über Ihren Browser an, so dass SSO und MFA sich wie im Web verhalten, und sie
  öffnet Office-Dokumente von Ihrem eigenen Datenträger in dem Editor, den Ihr Server
  betreibt - und jede Art von Datei, die eine App auf einem Ihrer Server öffnet.
- **Send to filex** (An filex senden) im Rechtsklickmenü Ihres Dateimanagers lädt Dateien und
  Ordner in den Ordner hoch, den Sie wählen
  ([wo es steht](docs/DESKTOP.md#send-to-filex-from-your-file-manager)).
- Headless-Rechner bekommen dieselbe Engine: `filex sync` und `filex client`.

**Installieren Sie sie** aus dem Microsoft Store (Windows 10/11) oder dem Snap Store (Ubuntu
und andere Linux-Distributionen mit snapd):

<p>
<a href="https://apps.microsoft.com/detail/9PKXDJLVZWXW"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/ms-store-light.svg"><img src="docs/badges/ms-store-dark.svg" alt="Aus dem Microsoft Store herunterladen" height="52"></picture></a>&nbsp;&nbsp;&nbsp;
<a href="https://snapcraft.io/filex-app"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/badges/snap-store-white.svg"><img src="docs/badges/snap-store-black.svg" alt="Im Snap Store erhältlich" height="52"></picture></a>
</p>

oder mit einem Paketmanager:

```bash
brew install brf-tech/filex/filex-app       # macOS 13+ (Apple Silicon), Homebrew tap BRF-Tech/homebrew-filex
sudo snap install filex-app                 # the same snap as the badge above
winget install BRFTech.filex-app            # Windows 10/11, x64 and arm64: the installer from the release
```

**Android** - [filex für Android](https://github.com/BRF-Tech/filex-mobile) (Beta): Ihr Server auf Ihrem Smartphone, mit Fingerabdrucksperre, Offline-Dateien und „Share to filex“. Installation mit Obtainium oder per APK. Ab der Version nach 0.2.0-beta.2 können Sie sich anmelden, indem Sie einen Code scannen, den Ihr filex zeigt.

<details>
<summary><b>Mehr zur Installation und zur CLI</b> - der Store-Build, winget, die Release-Downloads, Linux, arm64, die Client-Befehle</summary>

Der Store-Build (*filex File Manager*) ist die einzige Windows-Variante, die signiert ist -
Microsoft signiert sie -, und der Store hält sie aktuell. `winget install BRFTech.filex-app`
installiert stattdessen den Windows-Installer aus dem Release, der sich danach selbst
aktualisiert. Installer, portable `.exe`, AppImage, `.deb`, `.rpm` und `.dmg` sind dem
[neuesten Release](https://github.com/BRF-Tech/filex/releases/latest) angehängt - noch
nicht signiert, rechnen Sie also beim Windows-Installer mit einer SmartScreen-Meldung.
Details: [docs/DESKTOP.md](docs/DESKTOP.md). Die CLI allein:
`brew install brf-tech/filex/filex`, unter Windows `winget install BRFTech.filex`
([docs/CLI.md](docs/CLI.md)).

Unter Linux brauchen `.deb` und `.rpm` nichts; ab Ubuntu 23.10 braucht ein AppImage einmalig
ein AppArmor-Profil ([AppImage on recent Ubuntu](docs/DESKTOP.md#appimage-on-recent-ubuntu)),
und das Snap läuft innerhalb der strikten Snap-Isolierung
([The snap and the sandbox](docs/DESKTOP.md#the-snap-and-the-sandbox)). Jedes Release baut
auch für arm64: den Server, die Images und die Desktop-App unter Linux, Windows on Arm und
Apple Silicon ([docs/INSTALLATION.md → ARM (arm64)](docs/INSTALLATION.md#arm-arm64)). Alles,
was die App kann: [docs/FEATURES.md → Desktop app, phone and CLI](docs/FEATURES.md#desktop-app-phone-and-cli).

Dieselbe Binärdatei ist auch ein Client für Server, Skripte und Headless-Rechner:

```bash
filex client login --url https://files.example.com
filex client upload build/report.pdf docs://ci-artifacts/
filex client mv docs://ci-artifacts/report.pdf archive://2026/   # across storages, waits for the job
filex client run convert convert docs://data/table.csv --param target=xlsx

filex sync add ~/Documents/work docs://work   # the engine the desktop app uses
filex sync run --watch 30s
```

Siehe [docs/CLI.md](docs/CLI.md) und [docs/SYNC.md](docs/SYNC.md). Für einen Server mit einem
selbstsignierten Zertifikat behält `filex client login --insecure-skip-tls-verify` den
Schalter nur für diese eine Adresse, und in der Desktop-App steht er bei der Anmeldung unter
**Advanced** (Erweitert): Das ist nicht sicher, dem Zertifikat zu vertrauen ist also der
bessere Weg ([A server with a self-signed certificate](docs/CLI.md#a-server-with-a-self-signed-certificate)).
Ein Server ganz ohne HTTPS wird, abgesehen von `localhost`, nur unter einer privaten
IPv4-Adresse akzeptiert, die Sie selbst eingeben (`10.0.0.0/8`, `172.16.0.0/12`,
`192.168.0.0/16` oder das von Tailscale verwendete gemeinsame Netz `100.64.0.0/10`), und erst,
wenn Sie die Warnung gelesen und zugestimmt haben: Reines HTTP verschlüsselt weder Ihre Dateien
noch Ihre Anmeldung ([docs/DESKTOP.md → Signing in](docs/DESKTOP.md#signing-in)).

</details>

<br>

## In Ihre Anwendung einbetten

**Ein echter Dateimanager in Ihrem eigenen Produkt.**

Dieselbe Oberfläche gibt es als Vue-3-Komponente, als React-Komponente und als
frameworkunabhängige Webkomponente `<filex-explorer>`, mit Ihrem eigenen filex-Server
dahinter. Ein beschränkter API-Schlüssel bindet sie an einen Ordner pro Mandant, und das
setzt das Backend durch, nicht das Widget. Die Webkomponente braucht zwei Zeilen:

```html
<script type="module" src="https://cdn.jsdelivr.net/npm/@brftech/filex/dist/filex.js"></script>
<filex-explorer api-base="http://localhost:5212" sidenav connections ui-profile="simple"></filex-explorer>
```

<p align="center"><img src="https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png" alt="Eingebettete Webkomponente" width="860"></p>

<details>
<summary><b>Vue 3 und React</b> - die beiden anderen Wrapper und wo die Details stehen</summary>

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

Stylesheets, Bundler, die Attribute `sidenav` / `connections` / `ui-profile`, ein Explorer, der
[seine Seite ausfüllt](docs/INTEGRATION.md#size-and-frame) und ihr mitteilt, ob er hell oder
dunkel ist, die Sprache einer Einbettung (die ihres Besuchers, mit einer eigenen
Spracheinstellung), beschränkte API-Schlüssel für mandantenfähige Host-Anwendungen, ein
Sitzungs-Cookie von einem anderen Ursprung (Origin), das Drucken aus einer App, Single Sign-on
im Frame Ihrer Seite, eine Ihrer Anwendungen, die mit **Erlauben** den eigenen Schlüssel einer
Person verbindet, und die eigenen Downloads, das Teilen-Menü, die Uploads und die
Zurück-Taste einer Shell
([die Hooks, die die Android-App verwendet](docs/INTEGRATION.md#4i-a-shell-around-the-explorer-download-share-and-back)):
[docs/INTEGRATION.md](docs/INTEGRATION.md), zusammengefasst in
[docs/FEATURES.md → Embedding](docs/FEATURES.md#embedding). ⚠ Halten Sie Pakete und Server auf
derselben Version ([docs/API.md](docs/API.md)).

<table>
<tr>
<td width="50%" valign="top">

![Mit mir geteilt](https://filex.sh/shots/sidenav/view-shared-1440.701985f25b9e.png)

<sub>Mit mir geteilt - Ordner, für die Ihnen andere Zugriff erteilt haben, keine Anleitung zum Einbinden</sub>

</td>
<td width="50%" valign="top">

![Eingebettete Webkomponente](https://filex.sh/shots/sidenav/embed-webcomponent-1440.b802d5b6ab56.png)

<sub>Eingebettet in die Seite eines anderen Produkts</sub>

</td>
</tr>
</table>

</details>

<br>

## Apps

**Neue Möglichkeiten mit Dateien, mit genau den Berechtigungen, die Sie genehmigt haben.**

Eine App ist ein WebAssembly-Modul, das in filex in einer Sandbox läuft, eine eigene
Oberfläche in einem Sandbox-Frame oder beides. Sie installieren sie über den Link eines
Stores oder über ihre GitHub-Adresse, lesen jede Berechtigung, die sie verlangt, und nichts
aktualisiert sich von selbst. Die Personen Ihres filex können auf der Seite **App-Store**
einen vertrauenswürdigen Store durchsuchen und Sie um eine App oder ein Speicher-Plug-in
bitten. Der Referenz-Store, [filex Apps](https://apps.filex.sh), ist ebenfalls Open Source
([BRF-Tech/filex-apps](https://github.com/BRF-Tech/filex-apps)): Jeder kann einen eigenen Store
betreiben. Sieben Apps gibt es als öffentliche Repositorys:

| App | Was sie hinzufügt |
|---|---|
| [E-Signatur](https://github.com/BRF-Tech/filex-sign) | Ein PDF unterschreiben oder andere darum bitten: Personen auf diesem filex unterschreiben darin, alle anderen über einen privaten Link, standardmäßig hinter einer PIN |
| [Konvertieren](https://github.com/BRF-Tech/filex-convert) | **Konvertieren…** für jede Datei oder Auswahl: Bilder, Video, Audio, Dokumente, E-Books, Archive, Daten, Untertitel und Schriftarten |
| [Office editor](https://github.com/BRF-Tech/filex-office-editor) | Word-, Excel- und PowerPoint-Dokumente im Editor von ONLYOFFICE, im Browser und ohne Document Server; seine für filex 0.56 gebauten Versionen 0.2.0 und 0.3.0 bringen verschlüsselte Ordner und mehrere Personen gleichzeitig dazu; Version 0.4.0, für filex 0.57 gebaut, öffnet jede Art, die ein Document Server öffnet (`.doc`, `.xls`, `.ppt`, `.csv`...), und bringt eine Office-Engine mit, die filex auf dem Server für Office-Vorschaubilder und -Konvertierungen ausführt ([docs/OFFICE-EDITOR.md](docs/OFFICE-EDITOR.md), [docs/ONLYOFFICE.md](docs/ONLYOFFICE.md#the-office-engine-without-a-document-server)) |
| [filextext](https://github.com/BRF-Tech/filextext-app) | Ein Ende-zu-Ende-verschlüsselter Text-Arbeitsbereich in einer einzigen `.fxtxt`-Datei |
| [draw.io](https://github.com/BRF-Tech/filex-drawio) | Der Diagrammeditor draw.io, für `.drawio`- und `.dio`-Dateien |
| [Videoplayer](https://github.com/BRF-Tech/filex-video) | Spielt Videos ab, auch die, die der Browser nicht abspielen kann (das 4:2:2-10-Bit-HEVC einer Kamera, ProRes, MXF, AVCHD, AVI, WMV): so, wie sie sind, oder vom ffmpeg des Servers umgewandelt, während Sie zusehen, auf der Grafikkarte, wenn es eine gibt ([GPU-Installation](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| [Folder colors](https://github.com/BRF-Tech/filex-folder-colors) | **Folder color…** auf einem oder mehreren Ordnern: eine Farbe und ein Symbol (eines von filex oder ein eigenes SVG), nur für Sie oder für alle, die den Ordner sehen; filex speichert es und zeichnet es in jeder Ansicht gleich |

Eine App, die Sie zulassen, kann eine Datei **gemeinsam** mit anderen bearbeiten - das Relay
von filex bringt ihre Änderungen in eine Reihenfolge, ohne sie zu lesen, und wer nur lesen
darf, sieht live zu - und eine Datei eines **verschlüsselten Ordners** öffnen, die Ihr Browser
für sie entschlüsselt und vor dem Speichern wieder verschlüsselt.

Eine App kann ein Video, mit dem sie geöffnet wurde, **streamen**, so, wie es ist, oder vom
ffmpeg des Servers umgewandelt, während es läuft, und wo Sie es zulassen, öffnet ihr Viewer
eine freigegebene Datei direkt auf der **Seite des Freigabelinks**, für jeden, der den Link
hat, und jede Regel des Links gilt weiter
([docs/APP-PLUGINS.md → A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063),
[für App-Autoren](docs/APP-PLUGINS-API.md#streaming-media-mediastream-063)).

Eine App kann außerdem verlangen, vor dem ersten Lauf einmal eingerichtet zu werden - ihre
eigenen Fragen, die Adressen, unter denen sie antwortet, wer sie benutzen darf -, einen kleinen
eigenen Datenspeicher neben der Datenbank von filex führen und eigene öffentliche Adressen
beantworten. Eine App mit der Rolle **Link-Kürzer** macht Links kurz: **Kurzlink erstellen** im
Freigabedialog, bei Dateianforderungen, in Meine Freigaben und bei jedem Upload eines Uploaders,
mit einem eigenen Code, wenn die App ihn zulässt
([docs/APP-PLUGINS.md → Short links](docs/APP-PLUGINS.md#short-links),
[für App-Autoren](docs/APP-PLUGINS-API.md#public-routes-060)).

Auch ein Sprachpaket ist eine App: Spanisch, Deutsch und Französisch gibt es als Beispiele.

In wenigen Minuten eine installieren: [docs/APP-PLUGINS.md → Install one](docs/APP-PLUGINS.md#install-one). Alle Funktionen der Apps im Detail: [docs/FEATURES.md → Apps](docs/FEATURES.md#apps).

<p align="center"><img src="https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png" alt="Die Felder auf dem Dokument platzieren" width="860"></p>

<details>
<summary><b>Screenshots der Apps</b> - eine Unterschriftsanfrage von Anfang bis Ende, eine App installieren, der Konverter, eine App mit eigener Oberfläche, gemeinsames Bearbeiten, die Datei eines verschlüsselten Ordners in einer App, ein Sprachpaket, Standard-Apps, Installation aus einem Store, eine App einrichten, Kurzlinks</summary>

Dana bittet einen Kollegen auf demselben filex und einen Partner außerhalb davon, eine
Vereinbarung zu unterschreiben. Die App ist
[E-Signatur](https://github.com/BRF-Tech/filex-sign); jeden Bildschirm zeichnet filex, und
der Link, den der Partner bekommt, ist eine gewöhnliche Freigabe.

<table>
<tr>
<td width="50%" valign="top">

![Die Felder einer Unterschriftsanfrage festlegen](https://filex.sh/shots/signing/sign-define-1440.63ea72b13724.png)

<sub>Legen Sie die Felder fest - benennen Sie jedes und geben Sie an, wem es gehört; das Dokument kommt als Nächstes</sub>

</td>
<td width="50%" valign="top">

![Die Felder auf dem Dokument platzieren](https://filex.sh/shots/signing/sign-place-1440.696a10b65be8.png)

<sub>Platzieren Sie sie - wählen Sie ein Feld, tippen Sie dort auf die Seite, wo es hingehört</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die PIN-Abfrage des externen Unterzeichners](https://filex.sh/shots/signing/sign-outside-pin-1440.79823cf0f827.png)

<sub>Der Link des Partners - der eine öffentliche Bildschirm von filex, im Namen Ihrer Instanz, hinter einer PIN</sub>

</td>
<td width="50%" valign="top">

![Der externe Unterzeichner füllt seine Felder aus](https://filex.sh/shots/signing/sign-outside-fill-1440.ab00273c647a.png)

<sub>…und was sich dahinter öffnet: nur die eigenen Felder - hier ein Name, getippt in der Schrift, die die anfordernde Person gewählt hat (gezeichnet und hochgeladen sind die beiden anderen)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Das gesperrte Dokument mit geöffnetem Bereich „Unterschriften“](https://filex.sh/shots/signing/sign-status-1440.311048b75a03.png)

<sub>Solange es im Umlauf ist - das Dokument ist für alle eingefroren, in seinen Details steht, wer unterschrieben hat</sub>

</td>
<td width="50%" valign="top">

![Die Berechtigungsprüfung des Installationsassistenten](https://filex.sh/shots/apps/apps-install-review-1440.ede02e8b845f.png)

<sub>Eine App installieren - jede Berechtigung, die sie verlangt, in klaren Worten, bevor irgendetwas läuft</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die Detailansicht einer installierten App](https://filex.sh/shots/apps/apps-detail-1440.a774b7cc60dd.png)

<sub>Eine installierte App - woher sie stammt, ihr Fingerabdruck und jede Berechtigung, die sie hat, in klaren Worten (ihre Einstellungen und ihre Aktionen folgen weiter unten auf der Seite)</sub>

</td>
<td width="50%" valign="top">

![Der Assistent des Konverters](https://filex.sh/shots/apps/convert-wizard-1440.231ada006fd6.png)

<sub>Der Konverter, eine weitere App - jedes Ziel unter seiner Kategorie, drei Schritte</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die Prüfung bei der Installation einer App mit eigener Oberfläche](https://filex.sh/shots/apps/app-interface-review-1440.970f87ce958a.png)

<sub>Eine App, die ihre eigene Oberfläche mitbringt - die Prüfung zeigt den Fingerabdruck des Pakets, jede Adresse außerhalb davon (eine Live-Adresse ist eine Berechtigung, in Gelb) und was ein Browser nicht versprechen kann</sub>

</td>
<td width="50%" valign="top">

![Die eigene Oberfläche einer App, als Vorschau einer Datei geöffnet](https://filex.sh/shots/apps/app-interface-viewer-1440.519b23618156.png)

<sub>…und diese Oberfläche, mit ihrem eigenen Dateityp geöffnet, dort, wo sonst die Vorschau von filex wäre. Sie liest und speichert die Datei über filex, in einem Sandbox-Frame (eine kleine Beispiel-App, für diese Bilder geschrieben)</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Zwei Personen in einem Dokument: eine bearbeitet, die andere sieht zu](https://filex.sh/shots/officeapp/coedit-watcher-1280.904b31e20f36.png)

<sub>Gemeinsam bearbeiten - Dana tippt, und Sam, der nur lesen darf, sieht jede Änderung und ihren Cursor über das Relay von filex ankommen ([Gemeinsam bearbeiten](docs/APP-PLUGINS-API.md#editing-together-coedit-056); eine Beispiel-App, für diese Bilder geschrieben)</sub>

</td>
<td width="50%" valign="top">

![Eine Datei eines verschlüsselten Ordners, in einer App geöffnet, vom Browser entschlüsselt](https://filex.sh/shots/e2eapp/app-encrypted-folder-1280.68d1b5691059.png)

<sub>Eine Datei eines Ende-zu-Ende-verschlüsselten Ordners in einer App, die Sie zugelassen haben - Ihr Browser entschlüsselt sie für die App und verschlüsselt, was gespeichert wird, und der Server hält weiterhin nur Chiffretext (dieselbe Beispiel-App; [In einer App bearbeiten](docs/E2E-ENCRYPTION.md#editing-in-an-app))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Die Liste „Apps“, ein Sprachpaket unter den Apps](https://filex.sh/shots/langpack/apps-list-1440.f0f81d66c181.png)

<sub>Jede App auf der Instanz, darunter ein **Sprachpaket** - ein Manifest, in dem nichts läuft: Es sagt, wie viel von diesem filex es übersetzt, und mit ihm geht seine Sprache wieder</sub>

</td>
<td width="50%" valign="top">

![Plug-ins → Standard-Apps](https://filex.sh/shots/defaultapps/default-apps-1440.e2d12479bc23.png)

<sub>Standard-Apps - jeder Dateityp, den außer filex noch etwas verarbeitet: wer ihn öffnet und wer sein Vorschaubild erzeugt, in der Reihenfolge, die Sie festlegen ([Standard-Apps](docs/APP-PLUGINS.md#default-apps-which-app-opens-a-file-and-which-draws-its-thumbnail))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Ordner, gezeichnet mit ihren neuesten Dateien](https://filex.sh/shots/thumbnails/folders-grid-1440.72da5981bb84.png)

<sub>Ordnervorschauen - jeder Ordner, gezeichnet mit den drei Dateien, die zuletzt hineingekommen sind; die SVGs zeichnet die integrierte Engine von filex ([docs/thumbnails.md](docs/thumbnails.md#folder-previews))</sub>

</td>
<td width="50%" valign="top">

![Die Installationsprüfung, geöffnet über den Link eines Stores](https://filex.sh/shots/store/store-review-1440.711d77a0ed6c.png)

<sub>Installation aus einem Store - dieselbe Prüfung, markiert mit **Aus dem Store …**; der Lizenzschlüssel der kostenpflichtigen App ist nur an seinen ersten Zeichen zu sehen ([Installation aus einem Store](docs/APP-PLUGINS.md#installing-from-a-store))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Der erste Link von einem Store: vertrauen?](https://filex.sh/shots/store/store-trust-1440.ab4b9e896eff.png)

<sub>Der erste Link von einem Store - seine Adresse und die Fingerabdrücke seiner Schlüssel, zum Vergleichen, bevor Sie ihm vertrauen ([Vertrauenswürdige Stores](docs/APP-PLUGINS.md#trusted-stores))</sub>

</td>
<td width="50%" valign="top">

![Eine angehaltene kostenpflichtige App, das Hinweisband auf einer Seite des Adminbereichs](https://filex.sh/shots/store/store-license-held-1440.feb1dcaa0495.png)

<sub>Eine Lizenz, die der Store widerrufen hat - die App angehalten, *Nicht lizenziert*, nichts entfernt, und ein Hinweisband auf jeder Seite des Adminbereichs ([Kostenpflichtige Apps](docs/APP-PLUGINS.md#paid-apps))</sub>

</td>
</tr>
<tr>
<td width="50%" valign="top">

![Eine App einrichten: die Adressen, unter denen sie antwortet, eine unter der Adresse dieses filex und ein eigener Host](https://filex.sh/shots/shortlinks/setup-addresses-1440.39c565a62d2a.png)

<sub>Eine App einrichten - eine App, die unter eigenen Adressen antwortet, führt nichts aus, bis ihr Assistent abgeschlossen ist: ihre eigenen Fragen, wo sie antwortet, wer sie verwenden darf ([Eine App einrichten](docs/APP-PLUGINS.md#setting-an-app-up))</sub>

</td>
<td width="50%" valign="top">

![Der Dialog „Teilen“ nach „Kurzlink erstellen“: die kurze Adresse steht vorn, der volle Link ist eine Kopie entfernt](https://filex.sh/shots/shortlinks/share-short-dark-1440.677b087da655.png)

<sub>Kurzlinks - eine App mit der Rolle Link-Kürzer setzt **Kurzlink erstellen** in den Dialog „Teilen“, in Dateianforderungen, Meine Freigaben und Uploader ([Kurzlinks](docs/APP-PLUGINS.md#short-links))</sub>

</td>
</tr>
</table>

</details>

<br>

## KI-Agenten / MCP

**Ein Agent arbeitet in dem Ordner, den Sie ihm gegeben haben, und nirgendwo sonst.**

- Ein nativer **MCP-Server** unter `/api/ai/mcp` und eine REST-Schnittstelle unter
  `/api/ai`, beschrieben in einer OpenAPI-3.1-Datei. Ein Client, der nur eine URL annimmt,
  verbindet sich per **OAuth**: Die Person meldet sich im Browser bei filex an - gleich,
  welcher Identitätsanbieter dahintersteht - und genehmigt, was er tun darf; in einer
  mandantenfähigen Installation ist jede Adresse eines Mandanten ein eigener Aussteller.
- Ein API-Schlüssel trägt Berechtigungen pro Verb und kann auf einen einzigen Ordner
  beschränkt werden, und nichts, was er ausgibt, kann weiter reichen als der Schlüssel selbst.
- Eine große Datei geht über ein **Upload-Ticket**: eine kurzlebige, nur einmal verwendbare
  URL, sodass ihre Bytes nie durch den Kontext des Modells wandern.
- Ein **KI-Assistent im Explorer**, ausgeschaltet, bis ein Administrator ihn einrichtet:
  Anthropic, OpenAI oder jeder OpenAI-kompatible Server oder ein lokales Ollama, so dass nichts
  Ihr Netzwerk verlässt. Er arbeitet als die Person, die fragt, mit denselben MCP-Werkzeugen;
  eine Änderung lässt sich **rückgängig** machen, ein öffentlicher Link oder eine Änderung des
  Zugriffs wartet auf einer **Genehmigungskarte**, verschlüsselte Ordner erreichen nie ein
  Modell, und jeder Dateiinhalt, den er sendet, steht im Audit-Protokoll
  ([docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md)).
- **Suche nach Bedeutung und vorgeschlagene Tags**, ausgeschaltet, bis ein Administrator beides
  einzeln einschaltet: „Was bin ich schuldig“ findet die Rechnung, und die Tags einer Datei
  werden vorgeschlagen, nie von selbst geschrieben. Über ein lokales Ollama, OpenAI oder jeden
  OpenAI-kompatiblen Server; die Einstellungsseite sagt, was an welche Adresse gesendet wird,
  Personen finden nur, was sie öffnen dürfen, und verschlüsselte Ordner werden nie gesendet
  ([docs/AI-SEARCH.md](docs/AI-SEARCH.md)).

```bash
# OAuth: the client opens a browser for the sign-in
claude mcp add filex --transport http https://files.example.com/api/ai/mcp

# an API key
claude mcp add filex --transport http https://files.example.com/api/ai/mcp \
  --header "Authorization: Bearer <api-token>"
```

Was ein Agent tun kann, was ein Schlüssel nie ausgeben kann, verschlüsselte Ordner und
Upload-Tickets: [docs/FEATURES.md → AI agents and MCP](docs/FEATURES.md#ai-agents-and-mcp);
die Referenz ist [docs/MCP.md](docs/MCP.md)
([Connecting with OAuth](docs/MCP.md#connecting-with-oauth-browser-sign-in)), die des
Assistenten [docs/AI-ASSISTANT.md](docs/AI-ASSISTANT.md).

<br>

# Umstieg von Nextcloud, Dropbox oder Google Drive

filex ist ein Dateimanager, keine Groupware-Suite. Was das neben vier Dingen bedeutet, von
denen Sie vielleicht kommen (File Browser ist eines davon):

| Sie kommen von | Mit filex |
|---|---|
| **Nextcloud**<br>Eine Plattform für die Zusammenarbeit, die Sie selbst betreiben oder von einem Anbieter beziehen: Dateien und rundherum Kalender, Kontakte, E-Mail, Chat, Videoanrufe und ein Online-Office. Eine PHP-Anwendung hinter einem Webserver, mit einer Datenbank. | Nur der Dateiteil.<br>Eine einzige Go-Binärdatei mit SQLite darin (PostgreSQL oder MySQL, wenn Sie wollen).<br>Eine Desktop-App mit Live-Ordner-Sync, Freigabelinks, SSO und LDAP.<br>Office-Dokumente, allein oder gemeinsam, in der Office-Editor-App oder in dem ONLYOFFICE, das Sie anbinden.<br>Jede Person holt ihre eigenen Dateien über das Menü „Neu“ herüber ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).<br>Kein Kalender, keine Kontakte, keine E-Mail, kein Chat, keine Videoanrufe. |
| **Dropbox**, **Google Drive**<br>Gehostete Dienste: Ihre Dateien liegen auf den Servern des Anbieters, unter seinem Kontingent und seinen Bedingungen. | Ihr eigener Server und der Speicher, den Sie schon haben: eine Festplatte, eine NAS-Freigabe, ein S3-Bucket.<br>Das Alltägliche ist da: eine Weboberfläche, Freigabelinks mit PIN und Ablaufdatum, Dateianforderungen, Papierkorb und Versionsverlauf.<br>Eine Desktop-App, die die Ordner, die Sie wählen, auf demselben Stand hält, auch wenn Sie offline sind.<br>Schritt-für-Schritt-Anleitungen, um Ihre Dateien herüberzuholen ([Move to filex](docs/MIGRATE.md)). |
| **File Browser**<br>Eine einzige Binärdatei, die eine Weboberfläche über ein Verzeichnis legt, auf das Sie sie richten, mit Benutzerkonten (jeweils mit eigenem Bereich und eigenen Berechtigungsschaltern), Erlaubnis- und Sperrregeln pro Pfad und Freigabelinks mit Passwort und Ablaufdatum. Sein Repository ist archiviert, und seine [README](https://github.com/filebrowser/filebrowser) sagt, dass es keine weiteren Releases, Fehlerbehebungen oder Sicherheitskorrekturen geben wird. | Derselbe Start mit einem einzigen Befehl.<br>Mehrere Speicher nebeneinander.<br>Rollen und Gruppen über dem Zugriff pro Ordner; OIDC-Single-Sign-on und LDAP eingebaut.<br>Papierkorb und Versionen, Volltextsuche.<br>Derselbe Baum, erreichbar als S3, SFTP, FTPS, NFSv3 und WebDAV. |

**Was filex nicht hat**, egal, woher Sie kommen:

- **Eine iOS-App.** Auf iPhone und iPad ist filex die Web-App, die sich wie
  eine App installieren lässt
  ([Auf einem Smartphone oder Tablet](docs/DESKTOP.md#on-a-phone-or-a-tablet-the-web-app)),
  aber eine Verbindung braucht, um Dateien anzuzeigen; ist sie geschlossen, kommen
  Benachrichtigungen als Web Push, sobald Sie das für das Gerät einschalten. Für Android gibt es eine eigene App, als Beta: [filex für Android](https://github.com/BRF-Tech/filex-mobile).
- **Platzhalterdateien im Finder.** Unter macOS (und Linux) kopiert die Desktop-App die Ordner,
  die Sie auf dem Computer behalten, und alles andere bleibt in ihrem eigenen Fenster online
  ([docs/DESKTOP.md](docs/DESKTOP.md#keeping-folders-on-this-computer)); im Explorer unter
  Windows gibt es sie ([Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows)).
- **Einen in die Binärdatei eingebauten Office-Editor.** Office-Dokumente werden - allein
  oder gemeinsam - in der Office-Editor-App bearbeitet, die Sie installieren
  ([`filex-office-editor`](https://github.com/BRF-Tech/filex-office-editor), der Editor von
  ONLYOFFICE im Browser, ohne Document Server), oder in einem ONLYOFFICE Document Server, den
  Sie anbinden; ohne beides öffnen sie sich in einer schreibgeschützten Vorschau
  ([docs/ONLYOFFICE.md](docs/ONLYOFFICE.md)).

<details>
<summary><b>Der Umzug</b> - was mitkommt und was nicht</summary>

- Wo die Dateien schon an einem Ort liegen, den filex einbinden kann - ein Ordner auf einer
  Festplatte oder einer NAS-Freigabe, ein Präfix in einem S3-Bucket, ein SFTP-, FTP- oder
  WebDAV-Server -, ist der Umzug ein Einbinden, keine Migration. filex speichert Dateien
  nicht selbst: Richten Sie einen Speicher auf diesen Ordner, und die Dateien sind da, so
  wie sie sind.
- Dateien in einem Nextcloud-Konto kopiert die Person herüber, der sie gehören, über das Menü
  „Neu“ ([Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md)).
- Dateien in Google Drive, Dropbox, OneDrive oder SharePoint werden mit rclone oder über den
  Download des Dienstes kopiert: filex verbindet sich nicht selbst mit diesen Konten. Die
  Anleitungen führen Schritt für Schritt, mit einer Prüfung am Ende (auf Englisch:
  [Move to filex](docs/MIGRATE.md), [Google Drive](docs/IMPORT-GOOGLE-DRIVE.md),
  [Dropbox](docs/IMPORT-DROPBOX.md), [OneDrive](docs/IMPORT-ONEDRIVE.md)).
- Nur die Dateien ziehen um: Die Links, Berechtigungen und der Versionsverlauf, die das
  alte System hatte, werden nicht importiert.
- Was filex hinzufügt - Papierkorb, Versionsverlauf, Entwürfe -, liegt in versteckten
  Ordnern im Wurzelverzeichnis des Speichers, und ein Ordner, den Sie Ende-zu-Ende
  verschlüsseln, enthält von da an Geheimtext
  ([docs/STORAGE.md](docs/STORAGE.md), [docs/TRASH-VERSIONING.md](docs/TRASH-VERSIONING.md)).

</details>

<br>

# Selbst hosten mit Compose oder Helm

Das `docker run` oben genügt, um filex auszuprobieren. Für eine produktive Installation
liegen fertige Stacks in [`deploy/`](deploy/):

- **[`deploy/compose/`](deploy/compose/)** - Docker Compose:
  - **minimal** - filex + SQLite + lokaler Datenträger (ein Dienst, null Abhängigkeiten).
  - **full** - filex + PostgreSQL + Redis + Caddy (automatisches HTTPS) sowie zuschaltbare
    Add-ons: **Drawio**, ein **S3-Server** (Versity S3 Gateway) und ein optionaler
    **ONLYOFFICE Document Server**, festgelegt auf die Version, mit der filex getestet wird.
    Schalten Sie jedes mit einem Compose-Profil in `.env` ein oder aus. Office-Dokumente
    brauchen keines davon (die [App „Office editor“](#apps) bearbeitet sie im Browser, und ihre
    Engine zeichnet auf dem Server ihre Vorschaubilder und konvertiert sie), und die
    Konvertierung übernimmt die [App „Konvertieren“](#apps), kein Sidecar.
- **[`deploy/helm/filex/`](deploy/helm/filex/)** - ein Helm-Chart für Kubernetes
  (Deployment + PVC + optionaler Ingress), mit jedem Release veröffentlicht:
  `helm repo add brf-tech https://helm.brf.sh`, dann `helm install filex brf-tech/filex`
  (oder `oci://ghcr.io/brf-tech/charts/filex`). Jedes Add-on von oben ist ein
  `enabled`-Schalter in `values.yaml` - liefern Sie PostgreSQL / Redis / einen S3-Server mit,
  oder binden Sie einen externen ONLYOFFICE Document Server / Drawio an -, jede Einstellung für
  OIDC, LDAP und den Header-Proxy hat einen eigenen Schlüssel
  ([Anmeldeeinstellungen im Chart](docs/INSTALLATION.md#sign-in-settings-in-the-chart)), und
  ein `gpu`-Block gibt die Grafikkarte des Knotens an die Konvertierungen der Video-Apps
  ([docs/INSTALLATION.md → GPU with Kubernetes](docs/INSTALLATION.md#gpu-with-kubernetes-helm)).

Schritt-für-Schritt-Anleitungen für jede Ausbaustufe stehen in
[docs/INSTALLATION.md](docs/INSTALLATION.md). Um auszuprobieren, was das nächste Release
bringt, gibt es einen nächtlichen Build jeder Änderung, die auf GitHub die vollständige
Testmatrix bestanden hat - `ghcr.io/brf-tech/filex:nightly`, die Desktop-App auf
[filex.sh/nightly](https://filex.sh/nightly/) und den Kanal `edge` im Snap Store -, ohne
Support und nicht für die Daten, die Sie behalten
([docs/INSTALLATION.md → Nightly builds](docs/INSTALLATION.md#nightly-builds)).

filex läuft im Wurzelpfad eines eigenen Hosts oder unter einem Pfad eines gemeinsam
genutzten Hosts (`https://example.com/filex/`): eine Einstellung, `FILEX_BASE_PATH`, und
ein Proxy, der den vollständigen Pfad weitergibt - Beispiele für Caddy, nginx und Helm in
[docs/DEPLOYMENT.md → Serving filex under a sub-path](docs/DEPLOYMENT.md#serving-filex-under-a-sub-path).

Wenn es läuft, prüft **Admin → Wartung & Protokolle → Diagnose** oder
[`filex doctor`](docs/CLI.md#filex-doctor---check-a-local-installation) auf dem Server den
Datenträger für Zwischenablagen, ausstehende Migrationen, Einstellungen, die die Konfiguration
überschreiben, App-Fehler, den Update-Feed und jeden beschreibbaren Speicher (ein winziges
Objekt wird geschrieben, zurückgelesen und entfernt, ein Lauf hinterlässt also nichts).

<br>

# Dokumentation

Die Anleitungen sind als Website unter [docs.filex.sh](https://docs.filex.sh)
veröffentlicht, und das [vollständige Dokumentationsverzeichnis](docs/README.md) führt
jede Seite auf.

Beginnen Sie mit [Installation](docs/INSTALLATION.md), [Konfiguration](docs/CONFIGURATION.md),
der [Desktop-App](docs/DESKTOP.md), den [Protokollen](docs/PROTOCOLS.md), den
[Apps](docs/APP-PLUGINS.md) und [ONLYOFFICE](docs/ONLYOFFICE.md); eine Grafikkarte für die
Konvertierungen der Video-Apps behandelt
[GPU-Installation (für Videos)](docs/INSTALLATION.md#gpu-installation-for-videos).
[Funktionen](docs/FEATURES.md) gibt jeder Funktion einen Eintrag mit ihren Grenzen und ihrer
Anleitung, und die [FAQ](docs/FAQ.md) beantworten, was oft gefragt wird, etwa wie
Freigabelinks hinter Cloudflare Access offen bleiben. Liegen Ihre Dateien noch woanders,
beginnen Sie mit [Move to filex](docs/MIGRATE.md).

<br>

# Funktionen

| Bereich | Was Sie bekommen |
|---|---|
| **Der Explorer** | Ein einziges Layout im Adminbereich, in der Desktop-App und in jeder Einbettung: ein Navigationsbereich, Listen-, Raster- und Galerieansicht, Tabs, persönliche Tags und Team-Tags, Ordnerfarben und -symbole, die eine App setzt (Ihre oder die des Teams), Ordner, die sich öffnen, während ein gezogenes Element über ihnen gehalten wird, eine ⌘K-Befehlspalette, neu belegbare Tastenkürzel, viele Elemente mit einer Regel umbenannt und mit einem Rückgängig zurückgenommen, neue Dokumente aus dem Menü **+ Neu**, Uploads, die zeigen, wie schnell sie gehen und wie lange sie noch dauern, Kopien und Verschiebungen zwischen Speichern, die Sie anhalten, fortsetzen oder erneut versuchen können, ein Ordner oder eine Auswahl, als ein ZIP herausgezogen, und Designs, die ein Betreiber zusammenstellt ([Integration](docs/INTEGRATION.md), [Designs](docs/INTEGRATION.md#themes), [Ordnerfarben](docs/thumbnails.md#design-notes-066-folder-appearance), [Uploads](docs/UPLOADS.md), [Ordner, die sich beim Ziehen öffnen](docs/UPLOADS.md#folders-that-open-under-a-drag), [Übertragungssteuerung](docs/BACKEND.md#transfer-controls)) |
| **Speicher** | Lokale Datenträger, S3, FTP, SFTP, WebDAV und SMB/NAS nebeneinander eingebunden, kopieren und verschieben zwischen ihnen, und für alles andere ein Plug-in, aus dem Adminbereich oder einem App-Store; ein kleiner Agent, filex-watch, auf dem Rechner, dem ein über das Netzwerk erreichter Datenträger gehört, damit dort gemachte Änderungen sofort erscheinen; ein Import, mit dem jede Person ihre eigenen Nextcloud-Dateien herüberholt, und Anleitungen für Google Drive, Dropbox, OneDrive und andere Orte ([Speicher](docs/STORAGE.md), [Speicher-Plug-ins](docs/PLUGINS.md), [filex-watch](docs/FILEX-WATCH.md), [Move from Nextcloud](docs/IMPORT-NEXTCLOUD.md), [Move to filex](docs/MIGRATE.md)) |
| **Regeln** | Wenn eine Datei in einem Ordner ankommt oder nach Zeitplan: mit einem Tag versehen, kopieren, verschieben, in den Papierkorb legen oder Bescheid sagen, mit einer Vorschau vor dem Speichern; eine Regel handelt mit den Rechten ihres Besitzers, eine löschende wartet auf die Freigabe eines Administrators, und Administratoren sehen alle Regeln und können sie abschalten ([Regeln](docs/RULES.md)) |
| **Ohne Browser** | Derselbe Baum, bereitgestellt als S3, SFTP, FTPS, NFSv3 und WebDAV - ein Verschieben oder Löschen dort ist neben einem Speicher-Scan so sicher wie eines in der Weboberfläche -, dazu `filex mount` über HTTPS, ein Laufwerk unter Windows, macOS und Linux ohne Installation, das verschlüsselte Ordner öffnet und sagt, was noch nicht auf dem Server ist ([Protokolle](docs/PROTOCOLS.md), [Das Laufwerk](docs/CLI.md#filex-mount---the-server-as-a-folder)) |
| **Anmeldung** | OIDC, LDAP / Active Directory, Windows- und Linux-Konten, Grenzen für Anmeldeversuche und eine Bot-Prüfung bei der Anmeldung und in den öffentlichen Formularen - Turnstile oder reCAPTCHA, mit einem lokalen Arbeitsnachweis, wenn der Anbieter ausfällt; eine E-Mail-Adresse, die erst gilt, wenn ihr Inhaber sie bestätigt hat, und eine Mitteilung an die Person, wenn sich ein Gerät oder eine App mit ihrem Konto verbindet ([SSO](docs/SSO.md), [LDAP](docs/LDAP.md), [Betriebssystemkonten](docs/OS-LOGIN.md), [Bot-Schutz](docs/BOT-PROTECTION.md), [Eine E-Mail-Adresse ändern](docs/SSO.md#changing-an-email-address)) |
| **Personen und Zugriff** | Rollen und Berechtigungen pro Person, Gruppen, Zugriff pro Ordner, womit ein neues Konto beginnt - Rolle, Zugriff und Speicherkontingent, für alle oder pro Rolle -, offene Registrierung und eingebaute Mandantenfähigkeit, mit einem Speicherkontingent pro Mandant, einer Seite, die zeigt, was es füllt und welche Uploads noch offen sind, Personen, die im Adminbereich hinzugefügt und verschoben werden, und Einstellungen und Schalter einer App pro Mandant ([Berechtigungen](docs/PERMISSIONS.md), [Gruppen](docs/GROUPS.md), [Neue Konten](docs/RBAC.md#what-a-new-account-starts-with), [Kontingente](docs/QUOTAS.md#the-quota-a-new-account-starts-with), [Was ein Kontingent füllt](docs/QUOTAS.md#what-fills-a-quota-and-the-open-uploads), [Mandantenfähigkeit](docs/MULTI-TENANCY.md), [Die Personen eines Mandanten](docs/TENANT-ADMIN.md#a-tenants-people), [Apps in einem Mandanten](docs/MULTI-TENANCY.md#apps-in-a-tenant)) |
| **Freigaben** | Öffentliche Links mit PIN, Ablaufdatum und Download-Limit, Dateianforderungen und Einladungen zur Freigabe per E-Mail ([Freigaben](docs/SHARING.md)); Screenshot-Werkzeuge und Skripte, die hochladen und einen Link zurückbekommen ([Uploader](docs/UPLOADERS.md)); Kurzlinks über eine App ([Kurzlinks](docs/APP-PLUGINS.md#short-links)); jede E-Mail und jede öffentliche Seite eine bearbeitbare Vorlage ([Vorlagen](docs/TEMPLATES.md)) |
| **Schutz** | Papierkorb und Versionsverlauf, eine Schutzfrist von 30 Tagen, in der nichts endgültig verloren geht, ein Ordner oder Speicher, der auf einen früheren Zeitpunkt zurückgesetzt wird, ein SHA-256 für jede Datei und Uploads, die abgelehnt werden, wenn sie beschädigt ankommen, optionaler ClamAV-Scan, eine optionale Hintergrundprüfung auf Dateien, die auf dem Datenträger beschädigt wurden, Ende-zu-Ende-verschlüsselte Ordner, Replikation auf einen zweiten Speicher (mit einer ersten Kopie dessen, was schon da ist), ein Audit-Protokoll und ein Protokoll der Dateiaktivität - jeder Dateivorgang und Download über jedes Protokoll, mit Person und Herkunft, gefiltert und als CSV exportiert ([Papierkorb & Versionierung](docs/TRASH-VERSIONING.md), [Schutzfrist](docs/TRASH-VERSIONING.md#the-protection-period), [Zurücksetzen](docs/ADMIN-PANEL.md#rewind), [Prüfsummen](docs/UPLOADS.md#checksums), [Schutz](docs/PROTECTION.md), [Prüfung auf beschädigte Dateien](docs/PROTECTION.md#damaged-file-check), [E2E-Verschlüsselung](docs/E2E-ENCRYPTION.md), [Replikation](docs/REPLICATION.md), [Audit-Protokoll](docs/BACKEND.md#admin-audit-log), [Dateiaktivität](docs/ADMIN-PANEL.md#file-activity)) |
| **Viewer und Editoren** | Bilder, Video, Audio, PDF, Markdown, Code (Monaco), Office-Dokumente in der Office-Editor-App oder über ONLYOFFICE, draw.io-Diagramme, Mermaid-Diagramme, gezeichnet und als Text bearbeitet, 3D-Modelle und Archive in ZIP, 7z und TAR; ein Video, das der Browser nicht abspielen kann, sagt das und öffnet sich in der Videoplayer-App, die es auf dem Server umwandelt; nichts, was ein Viewer braucht, kommt aus einem CDN ([ONLYOFFICE](docs/ONLYOFFICE.md), [Archive](docs/ARCHIVES.md), [GPU-Installation](docs/INSTALLATION.md#gpu-installation-for-videos)) |
| **Suche und Vorschaubilder** | Volltextsuche, die Berechtigungen beachtet, in Ihrem Konto gespeicherte Suchen, optionale OCR für gescannte PDFs und Vorschaubilder für Bilder, Video, PDF, Ordner und Office-Dokumente - auf dem Server gezeichnet von der Engine der Office-Editor-App oder einem angebundenen ONLYOFFICE ([Suche](docs/SEARCH.md), [Gespeicherte Suchen](docs/SEARCH.md#saved-searches), [OCR](docs/SEARCH.md#scanned-pdf-indexing), [Vorschaubilder](docs/thumbnails.md)) |
| **Echtzeit** | Anwesenheit und Live-Aktualisierungen von Dateien über WebSocket, eine Markierung an einem Dokument, das jemand über WebDAV oder `filex mount` geöffnet hat, mit dem Namen, und gemeinsames Bearbeiten: eines Textes im eingebauten Editor oder mit `filex coedit` in Ihrem eigenen, auch in verschlüsselten Ordnern, und jeder Datei, die eine App öffnet, über das Relay von filex ([Echtzeit](docs/REALTIME.md), [Wer bearbeitet gerade](docs/CLI.md#who-is-editing-a-document), [Texte](docs/E2E-OFFICE.md#texts), [Gemeinsam in einer App bearbeiten](docs/APP-PLUGINS-API.md#editing-together-coedit-056)) |
| **Clients** | Eine Desktop-App, die Ordner und einzelne Dateien synchronisiert, öffnet und ändert, was der Computer behält, während der Server nicht erreichbar ist, den Server als Laufwerk einbindet, Dateien aus **Send to filex** im Dateimanager annimmt und unter Windows Dateien bei Bedarf in den Explorer bringt, eine Web-App, die ein Smartphone unter dem Namen und dem Logo Ihrer Instanz installiert, mit Zeilen, die sich für Teilen, Verschieben und Löschen zur Seite wischen lassen, eine CLI, Einbettungen als Vue-, React- und Webkomponente, eine REST-API und ein MCP-Server ([Desktop](docs/DESKTOP.md), [Ohne den Server](docs/DESKTOP.md#without-the-server), [Sync](docs/SYNC.md), [Files On-Demand](docs/DESKTOP.md#files-on-demand-in-file-explorer-windows), [CLI](docs/CLI.md), [Integration](docs/INTEGRATION.md), [MCP](docs/MCP.md)) |
| **KI-Suche** | Suche nach Bedeutung und vorgeschlagene Tags, standardmäßig aus, über ein lokales Ollama, OpenAI oder einen OpenAI-kompatiblen Server; der Index liegt in der eigenen Datenbank von filex, ohne Vektorerweiterung, die installiert werden müsste ([KI-Suche](docs/AI-SEARCH.md)) |
| **KI-Assistent** | Ein Assistent im Explorer, ausgeschaltet, bis Sie ihn einrichten, mit Anthropic, OpenAI oder einem OpenAI-kompatiblen Server oder einem lokalen Ollama; er arbeitet als die Person, die fragt, mit Rückgängig für Änderungen, Genehmigungskarten für das, was sich nicht zurücknehmen lässt, und sendet nie einen verschlüsselten Ordner an ein Modell ([KI-Assistent](docs/AI-ASSISTANT.md)) |
| **Apps und Sprachen** | Apps in einer Sandbox (E-Signatur, Konvertieren, Office editor, filextext, draw.io, Videoplayer, Folder colors), die über filex drucken, eine Datei über sein Relay gemeinsam bearbeiten und die Datei eines verschlüsselten Ordners nur öffnen, wenn Sie es zulassen, in Ihrem Browser entschlüsselt; die ein Video streamen, das der Server beim Abspielen umwandelt, eine freigegebene Datei auf der Seite ihres Links öffnen, wo Sie es zulassen, und Bilder mit Ihrer Kamera aufnehmen, die filex für sie öffnet; eine App, einmal in einem Assistenten eingerichtet, mit eigenen Daten und eigenen öffentlichen Adressen; Sprachpakete für das Web, die Desktop-App und die Smartphone-App und ein Layout von rechts nach links ([Apps](docs/APP-PLUGINS.md), [Eine App einrichten](docs/APP-PLUGINS.md#setting-an-app-up), [A viewer on share links](docs/APP-PLUGINS.md#a-viewer-on-share-links-063), [In einer App bearbeiten](docs/E2E-ENCRYPTION.md#editing-in-an-app), [RTL](docs/RTL.md)) |
| **Betrieb** | Eine Binärdatei oder ein Container; SQLite, PostgreSQL oder MySQL; ein Adminbereich mit einer einzigen Suche für jede Seite, jede Einstellung und jeden Datensatz; Webhooks, eine Glocke in der Anwendung und Web Push auf Smartphones und Browser, mit optionaler Zusammenfassung; eine Ansicht für Nutzung und Kosten (heute Backblaze B2); Update-Prüfungen, mit Patch-Releases, die sich selbst installieren, sobald Sie es erlauben; ein Diagnosebericht im Adminbereich oder von `filex doctor` ([Datenbanken](docs/DATABASES.md), [Adminbereich](docs/ADMIN-PANEL.md), [Benachrichtigungen](docs/NOTIFICATIONS.md), [Nutzung](docs/USAGE.md), [Updates](docs/UPDATES.md), [Diagnose](docs/CLI.md#filex-doctor---check-a-local-installation)) |

Jede Funktion als eigener Eintrag - wie sie sich verhält, ihre Grenzen und die Seite, die
sie beschreibt: [docs/FEATURES.md](docs/FEATURES.md).

<br>

# Architektur

Siehe [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

<details>
<summary><b>Die Bausteine auf einen Blick</b> - Treiber, Protokolle und Pakete in einem Diagramm</summary>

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

# Wie filex entsteht

filex hat einen einzigen Maintainer, der es mit KI-Coding-Agenten (Claude Code) baut. Der
Maintainer entscheidet, was filex ist und wie es funktioniert: die Architektur, das Daten-
und das Sicherheitsmodell und wie sich jede Funktion verhält. Die Agenten schreiben den
größten Teil des Codes innerhalb dieser Vorgaben, in Sprachen, mit denen der Maintainer
arbeitet. Etwa 85 % der Commits im Entwicklungsrepository tragen eine Zeile
`Co-Authored-By: Claude`; verborgen wird das also nicht.

Es ist KI-gestützt, aber kein ungeprüfter generierter Code:

- Jede Änderung durchläuft die Testkette, bevor sie aufgenommen wird: Go-Tests (auch unter
  dem Race-Detector), etwa 810 Vitest-Dateien, etwa 200 Playwright-Spezifikationen unter
  Chromium, Firefox und WebKit, Cypress sowie Datenbanktests mit SQLite, PostgreSQL und
  MySQL. Jedes Release wird erst getaggt, nachdem die vollständige Testmatrix von GitHub und
  ein Probelauf des Release-Workflows auf genau diesem Commit bestanden haben.
- Änderungen an Anmeldung, Berechtigungen, Freigaben und Verschlüsselung durchlaufen
  zusätzliche Prüfrunden, und ein roter Test wird repariert, nicht gelockert.
- Sicherheitsmeldungen werden offen behandelt: siehe [SECURITY.md](SECURITY.md) und die
  veröffentlichten Sicherheitshinweise. Eine unabhängige Prüfung hat es noch nicht gegeben.
- Die deutsche, spanische, französische und chinesische README sowie die deutschen,
  spanischen und französischen Sprachpakete sind maschinelle Übersetzungen, die noch kein
  Muttersprachler geprüft hat.

# Mitwirken

[![CI](https://img.shields.io/github/actions/workflow/status/BRF-Tech/filex/ci.yml?branch=main&label=ci)](https://github.com/BRF-Tech/filex/actions)

Issues und Pull-Requests sind willkommen; öffnen Sie vor einem umfangreicheren
Pull-Request ein Issue, das sagt, was Sie vorhaben. [docs/CONTRIBUTING.md](docs/CONTRIBUTING.md)
beschreibt den Arbeitsablauf, die Tests, die eine Änderung bestehen muss, und die Regeln für
die Dokumentation, und das Projekt folgt dem [Contributor Covenant](CODE_OF_CONDUCT.md). Ein
Sicherheitsproblem wird vertraulich gemeldet, wie [SECURITY.md](SECURITY.md) es beschreibt.
Was sich in jedem Release geändert hat, steht in [CHANGELOG.md](CHANGELOG.md). Jeden Tag um
10:00 Uhr Istanbuler Zeit wird aus dem, was `main` dann enthält, ein Release erstellt, sofern
es etwas Neues enthält; ein Pull-Request, der nach diesem Schnitt gemergt wird, erscheint mit
dem Release des nächsten Tages ([Release-Prozess](docs/CONTRIBUTING.md#release-process)).

<details>
<summary><b>Entwicklung</b> - aus dem Quellcode bauen, und was wo liegt</summary>

Benötigt Go 1.26 oder neuer, Node.js 20+ und pnpm 9+
([Aus dem Quellcode bauen](docs/INSTALLATION.md#build-from-source)).

```bash
git clone https://github.com/BRF-Tech/filex.git
cd filex
pnpm install
pnpm run build:all    # builds packages, web, then Go binary
./bin/filex serve
```

Unterverzeichnisse:
- `backend/` - Go-HTTP-Dienst (cmd/filex, internal/*, db/queries, db/migrations)
- `packages/core` - `@brftech/filex-core` (Vue-3-SFC, maßgebliche Quelle)
- `packages/webcomponent` - `@brftech/filex` (Webkomponenten-Wrapper)
- `packages/react` - `@brftech/filex-react` (React-Adapter über @lit/react)
- `web/` - Vue-3-Oberfläche des Adminbereichs (per `go:embed` in die Go-Binärdatei eingebettet)
- `desktop/` - Electron-App (gebündelter Hauptprozess, Synchronisierung im Infobereich,
  automatische Updates)
- `demo/` - eigenständige HTML-Demos für jedes Framework
- `e2e/` - Playwright-Suiten (Web, Einbettungen, paketierte Desktop-App) + `shots/`, die
  Skripte, die `pnpm shots` ausführt, um die oben gezeigten Screenshots aufzunehmen
  (veröffentlicht auf filex.sh, nicht im Repository abgelegt)
- `docker/` - Dockerfiles + compose
- `deploy/` - fertige Compose-Stacks + Helm-Chart (siehe [`deploy/`](deploy/))
- `docs/` - Markdown-Dokumentation
- `docs-site/` - VitePress-Website, veröffentlicht unter [docs.filex.sh](https://docs.filex.sh)

</details>

<br>

# Lizenz

MIT - siehe [LICENSE](LICENSE).

Die Store-Badges in [`docs/badges/`](docs/badges/) sind die eigenen Grafiken der Stores,
werden unverändert verwendet und fallen nicht unter diese Lizenz: Microsoft und das
Microsoft-Store-Badge sind Marken der Microsoft-Unternehmensgruppe; das Snap-Store-Badge
ist © Canonical Ltd., lizenziert unter
[CC BY-ND 2.0 UK](https://creativecommons.org/licenses/by-nd/2.0/uk/).

Nextcloud, Dropbox, Google Drive, File Browser und ONLYOFFICE sind Namen von Produkten
anderer Anbieter und werden hier nur verwendet, um diese zu beschreiben. filex ist mit
keinem davon verbunden und wird von keinem davon gesponsert oder empfohlen.
