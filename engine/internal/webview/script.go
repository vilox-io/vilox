package webview

import (
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
)

//go:embed dom.js
var domSource string

func fixedFunction(parameters, body string) string {
	return "function(" + parameters + "){\"use strict\";" + domSource + "\n" + body + "}"
}

var resolveRootFunction = fixedFunction("config", `return rootPath(this,config.rootPath);`)

// A frame bind must resolve the document the frame's committed navigation
// produced, never the initial about:blank document a pending navigation is
// about to replace: every later inspect/action compares that document's URL
// against the bind expectation. The URL check rides inside this single
// evaluation so a matching frame costs exactly one round trip. A mismatch
// yields null (no object), which the caller treats as a navigation still in
// flight and waits out within the protocol deadline.
func frameDocumentExpression(url string) string {
	encoded, err := json.Marshal(url)
	if err != nil {
		return "null"
	}
	return "document.location.href===" + string(encoded) + "?document:null"
}

var inspectFunction = fixedFunction("root,config", `if(this.location&&config.url&&this.location.href!==config.url)throw Error("WEBVIEW_DOCUMENT_UNAVAILABLE");const all=query(root,config.selector);const nodes=all.slice(0,1000);const shown=rootVisible(this,config.rootPath);return{snapshot:{complete:all.length<=1000,total:all.length,elements:nodes.map(element=>{const value=state(element);value.visible=value.visible&&shown;return value})},nodes};`)
var snapshotFunction = `function(){"use strict";return this.snapshot;}`
var frameHostFunction = fixedFunction("root,config", `const hosts=root.querySelectorAll(config.selector);if(hosts.length!==1||!['IFRAME','FRAME'].includes(hosts[0].tagName))throw Error("FRAME_OWNER_UNAVAILABLE");return hosts[0];`)
var frameRenderedFunction = fixedFunction("root,host,config", `return rendered(host)&&rootRendered(this,config.rootPath);`)
var framePointFunction = fixedFunction("root,host,config,point", `const box=host.getBoundingClientRect();if(host.offsetWidth<=0||host.offsetHeight<=0)return{x:0,y:0,visible:false,uncovered:false};const x=box.x+(host.clientLeft+point.x)*box.width/host.offsetWidth,y=box.y+(host.clientTop+point.y)*box.height/host.offsetHeight;const shown=point.x>=0&&point.y>=0&&point.x<host.clientWidth&&point.y<host.clientHeight&&visible(host)&&rootVisible(this,config.rootPath)&&x>=0&&y>=0&&x<this.defaultView.innerWidth&&y<this.defaultView.innerHeight;return{x,y,visible:shown,uncovered:shown&&this.defaultView.getComputedStyle(host).transform==='none'&&targetPointUncovered(this,config.rootPath,root,host,x,y)};`)
var frameScrollFunction = fixedFunction("root,host,config", `if(!rendered(host)||!rootRendered(this,config.rootPath))return{phase:'rejected',reason:'frame not rendered'};host.scrollIntoView({block:'center',inline:'center',behavior:'instant'});return{phase:'completed'};`)
var actionFunction = fixedFunction("root,capture,config", `
try{
 if(this.location&&config.url&&this.location.href!==config.url)throw Error("WEBVIEW_DOCUMENT_UNAVAILABLE");
 if(!capture || !capture.snapshot)throw Error("CAPTURE_UNAVAILABLE");
 if(!capture.snapshot.complete || capture.nodes.length!==1)throw Error("TARGET_CAPTURE_INCOMPLETE");
 const element=capture.nodes[0],before=state(element);
 before.visible=before.visible&&rootVisible(this,config.rootPath);
 if(!element.isConnected)throw Error("TARGET_REMOVED");
 if(!before.enabled)throw Error("TARGET_NOT_ENABLED");
 if(config.operation==="scroll") {
  if(!rendered(element) || !rootRendered(this,config.rootPath))throw Error("TARGET_NOT_RENDERED");
  element.scrollIntoView({block:"center",inline:"center",behavior:"instant"});
  return{phase:"completed"};
 }
 if(!before.visible || !rootVisible(this,config.rootPath))throw Error("ROOT_OR_TARGET_NOT_VISIBLE");
 if(!targetUncovered(this,config.rootPath,root,element))throw Error("TARGET_COVERED");
 if(config.operation==="fill" && !before.editable)throw Error("NOT_EDITABLE");
 if(config.operation==="click") { element.click();return{phase:"completed"}; }
 element.focus();
 const view=element.ownerDocument.defaultView;
 const prototype=element.tagName==="TEXTAREA"?view.HTMLTextAreaElement.prototype:view.HTMLInputElement.prototype;
 const setter=Object.getOwnPropertyDescriptor(prototype,"value").set;
 setter.call(element,config.text);
 element.dispatchEvent(new view.Event("input",{bubbles:true}));
 element.dispatchEvent(new view.Event("change",{bubbles:true}));
 return{phase:"completed"};
}catch(error){return{phase:"rejected",reason:String(error && error.message || "DOM_FAILED").slice(0,120)};}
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

type remoteResult struct {
	Result struct {
		ObjectID string          `json:"objectId"`
		Value    json.RawMessage `json:"value"`
	} `json:"result"`
	Exception json.RawMessage `json:"exceptionDetails"`
	WasThrown bool            `json:"wasThrown"`
}

func remoteObject(raw json.RawMessage) (string, error) {
	var result remoteResult
	if json.Unmarshal(raw, &result) != nil || len(result.Exception) > 0 || result.WasThrown || result.Result.ObjectID == "" {
		return "", errors.New("WEBVIEW_DOCUMENT_UNAVAILABLE")
	}
	return result.Result.ObjectID, nil
}
func remoteValue(raw json.RawMessage, out any) error {
	var result remoteResult
	if json.Unmarshal(raw, &result) != nil || len(result.Exception) > 0 || result.WasThrown || len(result.Result.Value) == 0 {
		return errors.New("WEBVIEW_RESULT_UNAVAILABLE")
	}
	return json.Unmarshal(result.Result.Value, out)
}
