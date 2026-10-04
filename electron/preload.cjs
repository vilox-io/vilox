const {contextBridge, ipcRenderer} = require('electron');
contextBridge.exposeInMainWorld('velaDesktop', {
  chooseDirectory: () => ipcRenderer.invoke('vela:choose-directory'),
  chooseFile: kind => ipcRenderer.invoke('vela:choose-file', kind),
});
