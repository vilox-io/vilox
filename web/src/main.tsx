import React from 'react';
import { createRoot } from 'react-dom/client';
import LabWorkbench from './lab-workbench';
import './workspace.css';
import './lab-workbench.css';

class Boundary extends React.Component<{children:React.ReactNode},{error:string}> {
  state = {error:''};
  static getDerivedStateFromError(error:Error) {return {error:error.message};}
  render() {return this.state.error ? <main className="fatal"><h1>工作台暂时无法显示</h1><p>已保存的数据和运行证据仍保留。</p><pre>{this.state.error}</pre><button onClick={()=>location.reload()}>重新连接</button></main> : this.props.children;}
}
createRoot(document.getElementById('root')!).render(<Boundary><LabWorkbench/></Boundary>);
