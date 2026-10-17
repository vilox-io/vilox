const {app, BrowserWindow, dialog, ipcMain, shell} = require('electron');
const path = require('node:path');
const os = require('node:os');

app.setName('Vilox');
if (process.platform === 'darwin') process.env.PATH = ['/opt/homebrew/bin', '/usr/local/bin', process.env.PATH || '/usr/bin:/bin:/usr/sbin:/sbin'].join(':');

let backend;
let window;
let closing = false;
let quitAllowed = false;

function trusted(event) {
  return window && event.sender === window.webContents && event.senderFrame === window.webContents.mainFrame && backend && new URL(event.senderFrame.url).origin === backend.url;
}

ipcMain.handle('vilox:choose-directory', async event => {
  if (!trusted(event)) throw new Error('Unsupported caller');
  const value = await dialog.showOpenDialog(window, {properties: ['openDirectory']});
  return value.canceled ? null : value.filePaths[0];
});
ipcMain.handle('vilox:choose-file', async (event, kind) => {
  if (!trusted(event)) throw new Error('Unsupported caller');
  const filters = kind === 'request'
    ? [{name: 'Vilox request', extensions: ['json']}]
    : kind === 'source'
      ? [{name: 'Requirements', extensions: ['xmind', 'xlsx', 'csv', 'docx', 'md', 'txt']}]
      : kind === 'config' ? [{name:'Vilox configuration',extensions:['ts','js','mjs']}] : undefined;
  if (!filters) throw new Error('Unsupported file type');
  const value = await dialog.showOpenDialog(window, {properties: ['openFile'], filters});
  return value.canceled ? null : value.filePaths[0];
});

app.whenReady().then(async () => {
  const {connectWorkspace} = await import('../dist/workspace-connection.js');
  const root = process.env.VILOX_HOME || path.join(os.homedir(), '.vilox');
  backend = await connectWorkspace(root);
  window = new BrowserWindow({
    width: 1380,
    height: 930,
    minWidth: 1024,
    minHeight: 720,
    title: 'Vilox · 智能移动测试',
    backgroundColor: '#f4f6fa',
    ...(process.platform === 'darwin' ? {titleBarStyle: 'hiddenInset', trafficLightPosition: {x: 16, y: 14}, roundedCorners: true} : {}),
    webPreferences: {preload: path.join(__dirname, 'preload.cjs'), nodeIntegration: false, contextIsolation: true, sandbox: true},
  });
  window.webContents.setWindowOpenHandler(({url}) => { if (url.startsWith('https://')) void shell.openExternal(url); return {action: 'deny'}; });
  window.webContents.on('will-navigate', (event, url) => { if (new URL(url).origin !== backend.url) event.preventDefault(); });
  window.on('close', event => { if (!quitAllowed) { event.preventDefault(); if (!closing) app.quit(); } });
  window.on('closed', () => { window = undefined; });
  await window.loadURL(backend.launchUrl);
}).catch(error => { dialog.showErrorBox('Vilox 启动失败', error instanceof Error ? error.message : String(error)); app.quit(); });

app.on('before-quit', event => {
  if (!backend || quitAllowed) return;
  event.preventDefault();
  if (closing) return;
  closing = true;
  backend.close().then(() => {
    closing = false;
    quitAllowed = true;
    app.quit();
  }, error => {
    closing = false;
    dialog.showErrorBox('Vilox 尚未安全关闭', error instanceof Error ? error.message : String(error));
    if (window && !window.isDestroyed()) window.show();
  });
});
app.on('window-all-closed', () => app.quit());
