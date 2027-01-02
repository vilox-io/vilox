package webview

import (
	_ "embed"
	"errors"
	"strings"

	dwebview "github.com/vilox-io/vilox-device/webview"
)

//go:embed dom.js
var domSource string

var remoteObject = dwebview.RemoteObject
var remoteValue = dwebview.RemoteValue

func fixedFunction(parameters, body string) string {
	return "function(" + parameters + "){\"use strict\";" + domSource + "\n" + body + "}"
}

var resolveRootFunction = fixedFunction("config", `return rootPath(this,config.rootPath);`)

var inspectFunction = fixedFunction("root,config", `
verifyRoot(this, root, config);
const all=query(root,config.selector);
const nodes=all.slice(0,1000);
const shown=rootVisible(this,config.rootPath);
const snapshot={complete:all.length<=1000,total:all.length,elements:nodes.map(element=>{
  const value=state(element);
  value.visible=value.visible&&shown;
  return value;
})};
return config.snapshotOnly ? snapshot : {snapshot,nodes};
`)
var snapshotFunction = `function(){"use strict";return this.snapshot;}`
var frameHostFunction = fixedFunction("root,config", `const hosts=root.querySelectorAll(config.selector);if(hosts.length!==1||!['IFRAME','FRAME'].includes(hosts[0].tagName))throw Error("FRAME_OWNER_UNAVAILABLE");return hosts[0];`)
var frameRenderedFunction = fixedFunction("root,host,config", `return currentFrame(this,root,host,config)&&rendered(host)&&rootRendered(this,config.rootPath);`)

// Evaluate a frame's layout once per snapshot. Only an input needs to hit
// test the live point against occlusion and the current transform.
const frameGeometry = `
const current = currentFrame(this, root, host, config);
const box = current && host.offsetWidth > 0 && host.offsetHeight > 0 ? host.getBoundingClientRect() : null;
const shown = box && visible(host) && rootVisible(this, config.rootPath);
const project = point => {
  if (!box) return {x:0, y:0, visible:false};
  const x = box.x + (host.clientLeft + point.x) * box.width / host.offsetWidth;
  const y = box.y + (host.clientTop + point.y) * box.height / host.offsetHeight;
  const inside = point.x >= 0 && point.y >= 0 && point.x < host.clientWidth && point.y < host.clientHeight;
  const visible = inside && shown && x >= 0 && y >= 0 && x < this.defaultView.innerWidth && y < this.defaultView.innerHeight;
  return {x, y, visible};
};
`

var frameProjectionFunction = fixedFunction("root,host,config,points", frameGeometry+`
return {current, points: points.map(project)};
`)
var framePointFunction = fixedFunction("root,host,config,point", frameGeometry+`
const result = project(point);
result.uncovered = result.visible && this.defaultView.getComputedStyle(host).transform === 'none'
  && targetPointUncovered(this, config.rootPath, root, host, result.x, result.y);
return result;
`)
var frameScrollFunction = fixedFunction("root,host,config", `
try {
 if(!currentFrame(this,root,host,config)||!rendered(host)||!rootRendered(this,config.rootPath))
  return {phase:"rejected",reason:"frame not rendered"};
} catch { return {phase:"rejected",reason:"frame changed"}; }
host.scrollIntoView({block:"center",inline:"center",behavior:"instant"});
return {phase:"completed"};
`)
var frameTargetFunction = fixedFunction("root,capture,config", `
const element=currentTarget(this,root,capture,config);
if(!enabled(element)||!rendered(element)||!rootRendered(this,config.rootPath))throw Error("TARGET_NOT_RENDERED");
return state(element).bounds;
`)
var actionFunction = fixedFunction("root,capture,config", `
let started=false;
try{
 if(!capture || !capture.snapshot)throw Error("CAPTURE_UNAVAILABLE");
 if(!capture.snapshot.complete)throw Error("TARGET_CAPTURE_INCOMPLETE");
 const element=currentTarget(this,root,capture,config),before=state(element);
 if(!before.enabled)throw Error("TARGET_NOT_ENABLED");
 if(config.operation==="scroll") {
  if(!rendered(element) || !rootRendered(this,config.rootPath))throw Error("TARGET_NOT_RENDERED");
  started=true;
  element.scrollIntoView({block:"center",inline:"center",behavior:"instant"});
  return{phase:"completed"};
 }
 if(!before.visible || !rootVisible(this,config.rootPath))throw Error("ROOT_OR_TARGET_NOT_VISIBLE");
 if(!targetUncovered(this,config.rootPath,root,element))throw Error("TARGET_COVERED");
 if(config.operation==="fill" && !before.editable)throw Error("NOT_EDITABLE");
 started=true;
 if(config.operation==="click") { element.click();return{phase:"completed"}; }
 element.focus();
 // A synchronous focus handler can replace or retarget the editor.
 currentTarget(this,root,capture,config);
 const view=element.ownerDocument.defaultView;
 const prototype=element.tagName==="TEXTAREA"?view.HTMLTextAreaElement.prototype:view.HTMLInputElement.prototype;
 const setter=Object.getOwnPropertyDescriptor(prototype,"value").set;
 setter.call(element,config.text);
 element.dispatchEvent(new view.Event("input",{bubbles:true}));
 element.dispatchEvent(new view.Event("change",{bubbles:true}));
 return{phase:"completed"};
}catch(error){
 if(started)return{phase:"unknown"};
 return{phase:"rejected",reason:String(error && error.message || "DOM_FAILED").slice(0,120)};
}
`)

func validateSelector(s Selector) error {
	if len(s.Steps) == 0 || len(s.Steps) > 16 {
		return errors.New("WEBVIEW_SELECTOR_REQUIRED")
	}
	for _, step := range s.Steps {
		switch step.Kind {
		case "css", "testId", "text", "label", "role":
			if strings.TrimSpace(step.Value) == "" || len(step.Value) > 4096 || len(step.Name) > 4096 {
				return errors.New("WEBVIEW_SELECTOR_INVALID")
			}
		case "nth":
			if step.Index == nil || *step.Index < 0 || *step.Index > 999 {
				return errors.New("WEBVIEW_SELECTOR_INDEX_INVALID")
			}
		default:
			return errors.New("WEBVIEW_SELECTOR_UNSUPPORTED")
		}
	}
	return nil
}

func validateRoots(roots []Root) error {
	if len(roots) > 16 {
		return errors.New("WEBVIEW_ROOT_DEPTH")
	}
	for _, root := range roots {
		if (root.Kind != "frame" && root.Kind != "shadow") || strings.TrimSpace(root.Selector) == "" || len(root.Selector) > 4096 || root.Kind == "frame" && root.ExpectedURL == "" {
			return errors.New("WEBVIEW_ROOT_INVALID")
		}
	}
	return nil
}
