const {contextBridge,ipcRenderer}=require('electron');
contextBridge.exposeInMainWorld('velaDesktop',{chooseDirectory:()=>ipcRenderer.invoke('vela:choose-directory'),chooseFile:kind=>ipcRenderer.invoke('vela:choose-file',kind),saveFilePull:input=>ipcRenderer.invoke('vela:save-file-pull',input),cancelFilePullSave:input=>ipcRenderer.invoke('vela:cancel-file-pull-save',input)});
