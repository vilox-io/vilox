const {contextBridge, ipcRenderer} = require('electron');
contextBridge.exposeInMainWorld('viloxDesktop', {
  chooseDirectory: () => ipcRenderer.invoke('vilox:choose-directory'),
  chooseFile: kind => ipcRenderer.invoke('vilox:choose-file', kind),
});
