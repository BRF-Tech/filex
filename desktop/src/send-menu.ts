// Where "Send to filex" stands in the operating system's file managers.
//
//   Windows (NSIS install)  the installer writes it and the uninstaller takes
//       it back (build/installer.nsh): the right-click entry, and "Send to".
//   Linux (.deb, .rpm, AUR, AppImage)  the running app writes one small file
//       per file manager that is installed, in the person's own data folder,
//       as it does for "Open with" (os-assoc.ts), unless App settings has it
//       off. Each one checks that the app is still there, and the after-remove
//       script of the .deb and the .rpm removes them (after-remove.tpl).
//   macOS (the .dmg)  a Quick Action in ~/Library/Services, written when the
//       person switches it on in App settings: a Mac app has no uninstaller,
//       so what is not asked for is not left behind. Started after the app is
//       gone, it removes itself.
//   Microsoft Store, Mac App Store, Snap, Flatpak, portable .exe  none: their
//       packages cannot write there, or promised to leave nothing behind.
//
// ⚠ PURE: the text of every file is built here (desktop/test/send.test.ts);
// main.ts writes them.

import { desktopExecWord, desktopString } from './channel.ts';
import type { StoreChannel } from './channel.ts';
import { SEND_FLAG } from './send.ts';

export type SendMenuRoute = 'installer' | 'linux' | 'mac' | 'none';

export function sendMenuRouteFor(o: {
  platform: NodeJS.Platform;
  channel: StoreChannel | null;
  packaged: boolean;
  portable: boolean;
  testRun: boolean;
}): SendMenuRoute {
  if (o.testRun || !o.packaged || o.portable || (o.channel && o.channel !== 'aur')) return 'none';
  if (o.platform === 'win32') return 'installer';
  if (o.platform === 'linux') return 'linux';
  if (o.platform === 'darwin') return 'mac';
  return 'none';
}

/** The entry's words. The installer says the same (build/installer.nsh). */
export const SEND_LABEL = { en: 'Send to filex', tr: "filex'e gönder" } as const;

/** The programs whose presence says a file manager is installed. */
export const FILE_MANAGERS = {
  nautilus: ['nautilus'],
  nemo: ['nemo'],
  thunar: ['thunar', 'Thunar'],
  kde: ['dolphin', 'konqueror', 'krusader'],
  pcmanfm: ['pcmanfm', 'pcmanfm-qt'],
} as const;
export type FileManager = keyof typeof FILE_MANAGERS;

export interface MenuFile {
  /** Below $XDG_DATA_HOME. */
  rel: string;
  body: string;
  mode: number;
}

const shQuote = (s: string) => "'" + s.replace(/'/g, "'\\''") + "'";

/** The names the Nautilus script goes by: Nautilus shows the file's own name. */
const NAUTILUS_DIR = 'nautilus/scripts/';

/** Every file this app has ever written here, for the ones no longer wanted. */
export function linuxMenuPaths(): string[] {
  return [
    NAUTILUS_DIR + SEND_LABEL.en,
    NAUTILUS_DIR + SEND_LABEL.tr,
    'nemo/actions/filex-send.nemo_action',
    'Thunar/sendto/filex-send.desktop',
    'kio/servicemenus/filex-send.desktop',
    'file-manager/actions/filex-send.desktop',
  ];
}

/**
 * The files for the file managers in `managers`. `program` is what the
 * package's own desktop entry starts (the launcher, or the AppImage).
 */
export function linuxMenuFiles(program: string, managers: readonly FileManager[], locale: 'en' | 'tr'): MenuFile[] {
  const exec = desktopExecWord(program) + ' ' + SEND_FLAG + ' %F';
  const names = [`Name=${SEND_LABEL.en}`, `Name[tr]=${SEND_LABEL.tr}`];
  const tryExec = 'TryExec=' + desktopString(program);
  const files: Record<FileManager, MenuFile> = {
    // GNOME Files has no other place a file can be put without a plugin of
    // its own: the entry stands under "Scripts". It is given names relative
    // to the folder it was opened in, and a name may start with a dash.
    nautilus: {
      rel: NAUTILUS_DIR + SEND_LABEL[locale],
      mode: 0o755,
      body: [
        '#!/bin/sh',
        '# Written by filex: "Send to filex" in the Scripts menu.',
        `[ -x ${shQuote(program)} ] || exit 0`,
        'for f do',
        '  shift',
        '  case $f in',
        '    /*) set -- "$@" "$f" ;;',
        '    *) set -- "$@" "$PWD/$f" ;;',
        '  esac',
        'done',
        `exec ${shQuote(program)} ${SEND_FLAG} "$@"`,
        '',
      ].join('\n'),
    },
    nemo: {
      rel: 'nemo/actions/filex-send.nemo_action',
      mode: 0o644,
      body: [
        '[Nemo Action]',
        ...names,
        `Exec=${exec}`,
        'Icon-Name=filex-app',
        'Selection=NotNone',
        'Extensions=any;',
        'Quote=double',
        `Dependencies=${desktopString(program)};`,
        '',
      ].join('\n'),
    },
    // Its "Send To" menu: the menu already says "send to", so the entry is
    // the place's name.
    thunar: {
      rel: 'Thunar/sendto/filex-send.desktop',
      mode: 0o644,
      body: ['[Desktop Entry]', 'Type=Application', 'Version=1.0', 'Name=filex', tryExec, `Exec=${exec}`, 'Icon=filex-app', ''].join('\n'),
    },
    // ⚠ Executable: KDE runs a service menu from a person's own folder only
    // when it is.
    kde: {
      rel: 'kio/servicemenus/filex-send.desktop',
      mode: 0o755,
      body: [
        '[Desktop Entry]',
        'Type=Service',
        'X-KDE-ServiceTypes=KonqPopupMenu/Plugin',
        'MimeType=all/all;',
        'Actions=filexSend;',
        tryExec,
        '',
        '[Desktop Action filexSend]',
        ...names,
        'Icon=filex-app',
        `Exec=${exec}`,
        '',
      ].join('\n'),
    },
    pcmanfm: {
      rel: 'file-manager/actions/filex-send.desktop',
      mode: 0o644,
      body: [
        '[Desktop Entry]',
        'Type=Action',
        ...names,
        'Icon=filex-app',
        'Profiles=send;',
        '',
        '[X-Action-Profile send]',
        'MimeTypes=all/all;',
        tryExec,
        `Exec=${exec}`,
        '',
      ].join('\n'),
    },
  };
  return managers.map((m) => files[m]);
}

// ─────────────────────────── macOS ───────────────────────────

/** The Quick Action's folder in ~/Library/Services. One name, whatever the
 *  language: Finder shows the menu title from inside it. */
export const MAC_SERVICE = 'Send to filex.workflow';

const xml = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const PLIST_HEAD = [
  '<?xml version="1.0" encoding="UTF-8"?>',
  '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">',
  '<plist version="1.0">',
];

/**
 * What the Quick Action runs. `open -n` starts a second filex with the
 * selection on its command line, which hands it to the running one and ends
 * (or is the first, when filex was closed); without -n a running app is only
 * brought forward and never sees the arguments.
 */
export function macServiceScript(appBundle: string): string {
  return [
    `app=${shQuote(appBundle)}`,
    'if [ ! -d "$app" ]; then',
    `  [ -n "$HOME" ] && /bin/rm -rf "$HOME/Library/Services/${MAC_SERVICE}"`,
    '  exit 0',
    'fi',
    `exec /usr/bin/open -n -a "$app" --args ${SEND_FLAG} "$@"`,
    '',
  ].join('\n');
}

/** The Quick Action's files, below MAC_SERVICE. */
export function macServiceFiles(appBundle: string, locale: 'en' | 'tr'): Array<{ rel: string; body: string }> {
  const info = [
    ...PLIST_HEAD,
    '<dict>',
    '  <key>CFBundleIdentifier</key><string>sh.brf.filex.desktop.send</string>',
    '  <key>CFBundleName</key><string>Send to filex</string>',
    '  <key>CFBundleShortVersionString</key><string>1.0</string>',
    '  <key>NSServices</key>',
    '  <array><dict>',
    '    <key>NSMenuItem</key>',
    `    <dict><key>default</key><string>${xml(SEND_LABEL[locale])}</string></dict>`,
    '    <key>NSMessage</key><string>runWorkflowAsService</string>',
    '    <key>NSRequiredContext</key>',
    '    <dict><key>NSApplicationIdentifier</key><string>com.apple.finder</string></dict>',
    '    <key>NSSendFileTypes</key><array><string>public.item</string></array>',
    '  </dict></array>',
    '</dict>',
    '</plist>',
    '',
  ].join('\n');
  const wflow = [
    ...PLIST_HEAD,
    '<dict>',
    '  <key>AMApplicationBuild</key><string>523</string>',
    '  <key>AMApplicationVersion</key><string>2.10</string>',
    '  <key>AMDocumentVersion</key><string>2</string>',
    '  <key>actions</key>',
    '  <array><dict>',
    '    <key>action</key>',
    '    <dict>',
    '      <key>AMAccepts</key>',
    '      <dict><key>Container</key><string>List</string><key>Optional</key><true/><key>Types</key><array><string>com.apple.cocoa.string</string></array></dict>',
    '      <key>AMActionVersion</key><string>2.0.3</string>',
    '      <key>AMApplication</key><array><string>Automator</string></array>',
    '      <key>AMProvides</key>',
    '      <dict><key>Container</key><string>List</string><key>Types</key><array><string>com.apple.cocoa.string</string></array></dict>',
    '      <key>ActionBundlePath</key><string>/System/Library/Automator/Run Shell Script.action</string>',
    '      <key>ActionName</key><string>Run Shell Script</string>',
    '      <key>ActionParameters</key>',
    '      <dict>',
    `        <key>COMMAND_STRING</key><string>${xml(macServiceScript(appBundle))}</string>`,
    '        <key>CheckedForUserDefaultShell</key><true/>',
    '        <key>inputMethod</key><integer>1</integer>',
    '        <key>shell</key><string>/bin/sh</string>',
    '        <key>source</key><string></string>',
    '      </dict>',
    '      <key>BundleIdentifier</key><string>com.apple.RunShellScript</string>',
    '      <key>CFBundleVersion</key><string>2.0.3</string>',
    '      <key>CanShowSelectedItemsWhenRun</key><false/>',
    '      <key>CanShowWhenRun</key><true/>',
    '      <key>Class Name</key><string>RunShellScriptAction</string>',
    '      <key>InputUUID</key><string>5B0F3A5E-6E0C-4B7B-9E0B-6B1C1A0F1E01</string>',
    '      <key>OutputUUID</key><string>5B0F3A5E-6E0C-4B7B-9E0B-6B1C1A0F1E02</string>',
    '      <key>UUID</key><string>5B0F3A5E-6E0C-4B7B-9E0B-6B1C1A0F1E03</string>',
    '    </dict>',
    '    <key>isViewVisible</key><integer>1</integer>',
    '  </dict></array>',
    '  <key>connectors</key><dict/>',
    '  <key>workflowMetaData</key>',
    '  <dict>',
    '    <key>serviceApplicationBundleID</key><string>com.apple.finder</string>',
    '    <key>serviceInputTypeIdentifier</key><string>com.apple.Automator.fileSystemObject</string>',
    '    <key>serviceOutputTypeIdentifier</key><string>com.apple.Automator.nothing</string>',
    '    <key>serviceProcessesInput</key><integer>0</integer>',
    '    <key>workflowTypeIdentifier</key><string>com.apple.Automator.servicesMenu</string>',
    '  </dict>',
    '</dict>',
    '</plist>',
    '',
  ].join('\n');
  return [
    { rel: 'Contents/Info.plist', body: info },
    { rel: 'Contents/document.wflow', body: wflow },
  ];
}

/** `/Applications/filex.app` from the binary inside it; null for anything else. */
export function macAppBundle(execPath: string): string | null {
  const m = /^(.*?\.app)\/Contents\/MacOS\/[^/]+$/.exec(execPath);
  return m ? m[1]! : null;
}
