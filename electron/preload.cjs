const {contextBridge,ipcRenderer}=require('electron');
contextBridge.exposeInMainWorld('mtestDesktop',{chooseDirectory:()=>ipcRenderer.invoke('mtest:choose-directory'),chooseFile:kind=>ipcRenderer.invoke('mtest:choose-file',kind),saveFilePull:input=>ipcRenderer.invoke('mtest:save-file-pull',input),cancelFilePullSave:input=>ipcRenderer.invoke('mtest:cancel-file-pull-save',input)});
