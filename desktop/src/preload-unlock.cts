// Preload for the window that asks for an encrypted folder's password.
//
// It asks about ONE folder on ONE drive, which the main process knows by the
// window: the page names neither, so it cannot ask to unlock another. What is
// typed goes to the main process and on to the drive's own process, and is
// kept by neither the page nor the app.
import { contextBridge, ipcRenderer } from 'electron';

contextBridge.exposeInMainWorld('filexUnlock', {
  get: () => ipcRenderer.invoke('unlock:get'),
  submit: (secret: string, recovery: boolean) => ipcRenderer.invoke('unlock:submit', secret, recovery),
  close: () => ipcRenderer.invoke('unlock:close'),
});
