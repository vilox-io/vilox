const {contextBridge,ipcRenderer}=require('electron');
contextBridge.exposeInMainWorld('mtestDesktop',{chooseDirectory:()=>ipcRenderer.invoke('mtest:choose-directory'),chooseFile:kind=>ipcRenderer.invoke('mtest:choose-file',kind)});
