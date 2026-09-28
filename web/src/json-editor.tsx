import React,{useEffect,useRef} from 'react';
import * as monaco from 'monaco-editor/editor/editor.api.js';
import {jsonDefaults} from 'monaco-editor/languages/features/json/register.js';
import 'monaco-editor/features/find/register.js';
import 'monaco-editor/features/folding/register.js';
import 'monaco-editor/features/format/register.js';
import 'monaco-editor/features/bracketMatching/register.js';
import EditorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import JsonWorker from 'monaco-editor/languages/features/json/json.worker.js?worker';

(self as any).MonacoEnvironment={getWorker:(_id:string,label:string)=>label==='json'?new JsonWorker():new EditorWorker()};
jsonDefaults.setDiagnosticsOptions({validate:true,allowComments:false,enableSchemaRequest:false,schemas:[]});
monaco.editor.defineTheme('mtest-json',{base:'vs',inherit:true,rules:[],colors:{'editor.background':'#f8faff','editorLineNumber.foreground':'#b3bfd0','editorGutter.background':'#f8faff','editor.lineHighlightBackground':'#edf3fc','editor.selectionBackground':'#dce9ff'}});

type Props={value:string;original?:string;readOnly?:boolean;onChange?:(value:string)=>void;label?:string};
export default function JsonEditor(p:Props){
 const container=useRef<HTMLDivElement>(null),instance=useRef<monaco.editor.IStandaloneCodeEditor|monaco.editor.IStandaloneDiffEditor|undefined>(undefined),model=useRef<monaco.editor.ITextModel|undefined>(undefined),original=useRef<monaco.editor.ITextModel|undefined>(undefined),callback=useRef(p.onChange);
 callback.current=p.onChange;
 useEffect(()=>{
  if(!container.current)return;
  const current=monaco.editor.createModel(p.value,'json');model.current=current;
  const options={theme:'mtest-json',automaticLayout:true,minimap:{enabled:false},fontSize:12,lineNumbersMinChars:3,scrollBeyondLastLine:false,wordWrap:'on' as const,tabSize:2,readOnly:!!p.readOnly,ariaLabel:p.label??'JSON 编辑器',padding:{top:12,bottom:12},renderValidationDecorations:'on' as const};
  if(p.original!==undefined){const before=monaco.editor.createModel(p.original,'json');original.current=before;const diff=monaco.editor.createDiffEditor(container.current,{...options,readOnly:true,renderSideBySide:false,originalEditable:false});diff.setModel({original:before,modified:current});instance.current=diff;}
  else instance.current=monaco.editor.create(container.current,{...options,model:current});
  const listener=current.onDidChangeContent(()=>callback.current?.(current.getValue()));
  return()=>{listener.dispose();instance.current?.dispose();current.dispose();original.current?.dispose();instance.current=undefined;model.current=undefined;original.current=undefined;};
 },[p.original!==undefined,p.readOnly]);
 useEffect(()=>{if(model.current&&model.current.getValue()!==p.value)model.current.setValue(p.value)},[p.value]);
 useEffect(()=>{if(original.current&&p.original!==undefined&&original.current.getValue()!==p.original)original.current.setValue(p.original)},[p.original]);
 const action=(name:string)=>{const editor=instance.current;if(editor&&'getAction'in editor)void editor.getAction(name)?.run();};
 return <div className="code-editor"><div className="code-toolbar"><span>{p.original===undefined?'JSON':'字段差异'}</span>{p.original===undefined&&<><button type="button" onClick={()=>action('actions.find')}>搜索</button><button type="button" onClick={()=>action('editor.foldAll')}>折叠</button><button type="button" onClick={()=>action('editor.unfoldAll')}>展开</button></>}<small>{p.readOnly?'只读':'修改将保存为独立版本'}</small></div><div ref={container} className="monaco-host"/></div>;
}
