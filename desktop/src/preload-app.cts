// Preload for the MAIN window — the app's own page (account rail + explorer +
// app settings).
//
// The page is ours, but it is still a renderer, so the bridge stays narrow and
// nothing here hands over a token by default. `token()` fetches one credential
// for one account at call time, which is what `<filex-explorer>`'s
// `auth: { kind: 'bearer', token: fn }` form is for — the value never has to sit
// in the page between requests.
import { contextBridge, ipcRenderer, webUtils } from 'electron';

contextBridge.exposeInMainWorld('filexApp', {
  isDesktop: true,
  // yeni-pencere:v1 — the page draws its own title bar (frameless window). On
  // macOS it leaves room for the native traffic lights instead of drawing
  // buttons; the page needs to know which.
  isMac: process.platform === 'darwin',
  // Our own window controls for the frameless MAIN window (Win/Linux). Act on
  // the window that sent them (main.ts win:* handlers).
  winMinimize: () => ipcRenderer.invoke('win:minimize'),
  winToggleMaximize: () => ipcRenderer.invoke('win:toggleMaximize'),
  winClose: () => ipcRenderer.invoke('win:close'),

  getState: () => ipcRenderer.invoke('state:get'),
  token: (accountId: string) => ipcRenderer.invoke('account:token', accountId),

  // accounts
  addAccount: () => ipcRenderer.invoke('auth:add'),
  signOut: (id: string) => ipcRenderer.invoke('auth:signOut', id),
  /** The browser sign-in again, for the same server — after the server stopped
   *  accepting this account's token. Keeps the account's folders. */
  reconnect: (id: string) => ipcRenderer.invoke('auth:reconnect', id),
  switchAccount: (id: string) => ipcRenderer.invoke('auth:switch', id),
  /** Opens the SERVER's admin panel in the system browser, not in here —
   *  `page: 'notifications'` for the bell's "Manage notifications" door. */
  openAdmin: (id: string, page?: string, record?: string) => ipcRenderer.invoke('account:openAdmin', id, page, record),
  /** #162 - the store screen ("App store"): the server's own page in a window
   *  of its own, the way a document opens (main.ts openStoreWindow). */
  openStore: (id: string) => ipcRenderer.invoke('account:openStore', id),
  /** This account's certificate switch (src/tls-trust.ts). */
  setSkipTLSVerify: (id: string, skip: boolean) => ipcRenderer.invoke('account:setSkipTLSVerify', id, skip),
  restartApp: () => ipcRenderer.invoke('app:restart'),

  // files
  /** Host-owned open: open a remote file in its OWN editor/viewer window, one
   *  per document. The explorer emits `file-opened` and the page calls this. */
  openDoc: (accountId: string, remote: string) =>
    ipcRenderer.invoke('doc:open', accountId, remote),
  storages: (accountId: string) => ipcRenderer.invoke('remote:storages', accountId),
  /** Without a server: the explorer's language as it was last read, the storages to open on (null: nothing is kept here),
   *  a folder as this computer has it, and a file in its own program. */
  keptLanguage: (accountId: string) => ipcRenderer.invoke('account:keptLanguage', accountId),
  offlineStorages: (accountId: string) => ipcRenderer.invoke('offline:storages', accountId),
  offlineList: (accountId: string, remote: string) => ipcRenderer.invoke('offline:list', accountId, remote),
  offlineOpen: (accountId: string, remote: string) => ipcRenderer.invoke('offline:open', accountId, remote),
  /** A change in a kept folder without the server, and what waits to be sent.
   *  ⚠ The path of what is added is read here: the page has none. */
  offlineDo: (accountId: string, op: unknown, file?: File) =>
    ipcRenderer.invoke('offline:do', accountId, op, file ? webUtils.getPathForFile(file) : undefined),
  offlinePending: (accountId: string, everything: boolean) => ipcRenderer.invoke('offline:pending', accountId, everything),
  /** The server's own logo + name (Branding settings), for the account rail. */
  branding: (accountId: string) => ipcRenderer.invoke('remote:branding', accountId),
  /** #47 — ⌘K across accounts: search / download on ANOTHER account's server,
   *  with the credential the main process keeps for it (never handed here). */
  searchAccount: (accountId: string, query: string, opts?: { limit?: number; scope?: string }) =>
    ipcRenderer.invoke('remote:search', accountId, query, opts),
  downloadRemote: (accountId: string, remote: string) =>
    ipcRenderer.invoke('remote:download', accountId, remote),

  // sync
  browse: (accountId: string, remotePath: string) =>
    ipcRenderer.invoke('remote:browse', accountId, remotePath),
  /** Sync a server folder with one the person picks here — or, with kind
   *  'file' (#510), a server file into a folder picked here, under its own
   *  name. accountId: the explorer's "Sync this folder…" / "Sync this
   *  file…" names its own account (#481); App settings passes none and means
   *  the active one. */
  addSync: (remotePath: string, accountId?: string, kind?: 'dir' | 'file') =>
    ipcRenderer.invoke('sync:add', remotePath, accountId, kind),
  removeSync: (id: string) => ipcRenderer.invoke('sync:remove', id),
  /** Files On-Demand (Windows): the active account's filex folder in File Explorer. */
  onDemandOn: () => ipcRenderer.invoke('sync:onDemandOn'),
  /** Items the engine holds for a decision: send them, or delete them from
   *  this computer (the main process asks first). */
  syncHoldUpload: (pairId: string) => ipcRenderer.invoke('sync:holdUpload', pairId),
  /** The folder of a pair is no filex drive, the person says (asked first). */
  syncAllow: (pairId: string) => ipcRenderer.invoke('sync:allow', pairId),
  syncHoldDiscard: (pairId: string) => ipcRenderer.invoke('sync:holdDiscard', pairId),
  openLocal: (p: string) => ipcRenderer.invoke('shell:openPath', p),

  // app settings
  setSettings: (patch: unknown) => ipcRenderer.invoke('settings:set', patch),

  // updates — the app keeps itself current; these are the manual affordances.
  checkUpdate: () => ipcRenderer.invoke('update:check'),
  installUpdate: () => ipcRenderer.invoke('update:install'),
  // Only meaningful on a macOS build that cannot swap itself (ad-hoc seal):
  // opens the feed's dmg in the browser instead of pretending to self-update.
  downloadUpdate: () => ipcRenderer.invoke('update:download'),
  // The Store build only: its login item is switched in Windows Settings.
  openStartupSettings: () => ipcRenderer.invoke('login:osSettings'),
  // The Store build only: where the filex.sh copy is removed.
  openAppsSettings: () => ipcRenderer.invoke('app:osAppsSettings'),

  /** Backs the navigator.share polyfill the page installs. See main.ts. */
  share: (data: unknown) => ipcRenderer.invoke('app:share', data),

  // Transfers happen in a background process and accounts can change from the
  // tray, so the page is told when to repaint rather than only being right at
  // the moment it opened.
  onChanged: (fn: () => void) => ipcRenderer.on('sync:changed', () => fn()),

  // selective sync — "keep on this computer". The explorer component calls
  // these through config.desktopSync; the account id pins which server's
  // pairs are meant, so a rail switch mid-flight cannot cross wires.
  syncKept: (accountId: string) => ipcRenderer.invoke('sync:kept', accountId),
  syncKeep: (accountId: string, remote: string, isFile?: boolean) => ipcRenderer.invoke('sync:keep', accountId, remote, isFile === true),
  syncUnkeep: (accountId: string, remote: string) => ipcRenderer.invoke('sync:unkeep', accountId, remote),
  syncReveal: (accountId: string, remote: string) => ipcRenderer.invoke('sync:reveal', accountId, remote),
  syncStatus: (accountId: string) => ipcRenderer.invoke('sync:status', accountId),
  setSyncRoot: (accountId: string) => ipcRenderer.invoke('sync:setRoot', accountId),
  onOpenSettings: (fn: () => void) => ipcRenderer.on('app:open-settings', () => fn()),

  // A native notification was clicked. The payload is the ALREADY RESOLVED
  // destination (see src/notifications.ts) — the page navigates to it, it does
  // not work out where "it" is. One resolver, three surfaces.
  onNotificationOpen: (fn: (p: unknown) => void) =>
    ipcRenderer.on('notify:open', (_e, p) => fn(p)),
  /** The unread count the main process just read from the bell (it polls for
   *  the OS notifications and the badge) — handed to the window's own bell
   *  instead of the window asking the server a second time. */
  onNotificationUnread: (fn: (p: { accountId: string; count: number }) => void) =>
    ipcRenderer.on('notify:unread', (_e, p) => fn(p)),
  /** The window's bell marked something read — the badge should move now. */
  notifyRefresh: () => ipcRenderer.invoke('notify:refresh'),

  // drag-out — handing real files to the OS. Two calls on purpose: the bytes
  // must be on disk before the drag can start (see src/drag-cache.ts), so the
  // explorer prepares first and only switches to the native drag once this
  // side says ready.
  dragPrepare: (accountId: string, items: unknown) => ipcRenderer.invoke('drag:prepare', accountId, items),
  dragStart: (accountId: string, items: unknown) => ipcRenderer.invoke('drag:start', accountId, items),
  /** The drag ended inside the window — stop waiting for a drop out there. */
  dragCancel: () => ipcRenderer.invoke('drag:cancel'),
  /** The button came up before the drag began. */
  dragRelease: () => ipcRenderer.invoke('drag:release'),
  dragStop: () => ipcRenderer.invoke('drag:stop'),
  // "Open with filex" — which document types this app can be a handler for,
  // whether the installer registered them, and the one action that can move the
  // OS's own default. Read-only plus a single button, deliberately: nothing
  // here can take a file type over on its own.
  openWith: () => ipcRenderer.invoke('openwith:state'),
  openWithSetDefault: () => ipcRenderer.invoke('openwith:setDefault'),
  // The kinds the apps on the person's servers open (src/app-kinds.ts): ask
  // the servers again now, and forget which server opens a kind when more
  // than one does. Both answer the same state as openWith.
  openWithRefresh: () => ipcRenderer.invoke('openwith:refresh'),
  openWithForgetChoices: () => ipcRenderer.invoke('openwith:forgetChoices'),
  /** The program documents outside filex are handed to: on or off, and
   *  choosing it. */
  openWithOther: (on: boolean) => ipcRenderer.invoke('openwith:other', on),
  openWithPickOther: () => ipcRenderer.invoke('openwith:pickOther'),

  // "Send to filex" — what the system's menu handed over, waiting for a
  // folder (src/send.ts). By id: this page never sees a path and cannot name
  // one. sendFiles puts the next part into this page's own #send-files input.
  onSendOffer: (fn: () => void) => ipcRenderer.on('send:offer', () => fn()),
  onSendWithdraw: (fn: () => void) => ipcRenderer.on('send:withdraw', () => fn()),
  sendPending: () => ipcRenderer.invoke('send:pending'),
  /** Dropped or picked in the explorer, going into a folder that is not
   *  encrypted: whether they may (main.ts mayBeReadable asks when they come
   *  from an encrypted one). ⚠ The paths stay here: the page has none. */
  uploadAllowed: (files: File[]) => ipcRenderer.invoke('upload:allowed', files.map((f) => webUtils.getPathForFile(f)).filter(Boolean)),
  sendTake: (id: string, encrypted: boolean) => ipcRenderer.invoke('send:take', id, encrypted),
  sendFiles: (id: string, from: number) => ipcRenderer.invoke('send:files', id, from),
  sendEnd: (id: string) => ipcRenderer.invoke('send:end', id),
  /** Where the entry stands on this computer, and (macOS) its switch. */
  sendMenu: () => ipcRenderer.invoke('send:menu'),
  sendSetMenu: (on: boolean) => ipcRenderer.invoke('send:setMenu', on),

  // "Mount as a drive": attach this account's server (or one storage), take it
  // off, and what its encrypted folders are. The token never crosses this
  // bridge, and neither does a folder's password: driveUnlock opens the window
  // that asks for it (src/preload-unlock.cts).
  driveState: () => ipcRenderer.invoke('drive:state'),
  driveMount: (accountId: string, storage?: string, letter?: string) => ipcRenderer.invoke('drive:mount', accountId, storage, letter),
  driveUnmount: (accountId: string, storage?: string) => ipcRenderer.invoke('drive:unmount', accountId, storage),
  driveUnlock: (id: string, folder: string) => ipcRenderer.invoke('drive:unlock', id, folder),
  driveLock: (id: string, folder: string) => ipcRenderer.invoke('drive:lock', id, folder),
  /** A button of one of its notices. */
  driveNotice: (id: string, notice: number, action: string) => ipcRenderer.invoke('drive:notice', id, notice, action),
  /** What becomes of a file that did not reach the server. The main process
   *  asks where to save it, and before anything is deleted. */
  driveRecover: (id: string, item: string, action: string) => ipcRenderer.invoke('drive:recover', id, item, action),
  onDriveChanged: (cb: () => void) => ipcRenderer.on('drive:changed', () => cb()),

  /** The log file's path — for a bug report, and for Settings to reveal. */
  logPath: () => ipcRenderer.invoke('app:logPath'),
  onDragProgress: (fn: (p: unknown) => void) =>
    ipcRenderer.on('drag:progress', (_e, p) => fn(p)),
});
