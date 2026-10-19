import AppKit
import WebKit
import Foundation
final class Probe:NSObject,WKNavigationDelegate{
    let view=WKWebView(frame:NSRect(x:0,y:0,width:240,height:160))
    let output:URL
    let payload:String
    init(payload:String,output:URL){self.payload=payload;self.output=output;super.init();view.navigationDelegate=self}
    func start(){view.loadHTMLString("<!doctype html><meta charset='utf-8'><canvas id='c' width='64' height='64'></canvas>",baseURL:URL(string:"https://localhost/"))}
    func webView(_ webView:WKWebView,didFinish navigation:WKNavigation!){let script="""
        const result={engine:navigator.userAgent,secure:isSecureContext,hasDecoder:typeof VideoDecoder!=='undefined',decoded:false,width:0,height:0};
        if(!result.hasDecoder)return result;
        const bytes=Uint8Array.from(atob(payload),c=>c.charCodeAt(0));let codec='avc1.42c01e';
        for(let i=0;i+7<bytes.length;i++){let n=0;if(bytes[i]===0&&bytes[i+1]===0&&bytes[i+2]===1)n=3;else if(bytes[i]===0&&bytes[i+1]===0&&bytes[i+2]===0&&bytes[i+3]===1)n=4;if(n&&(bytes[i+n]&31)===7){codec='avc1.'+Array.from(bytes.slice(i+n+1,i+n+4),x=>x.toString(16).padStart(2,'0')).join('');break}}
        result.codec=codec;const config={codec,optimizeForLatency:true};result.supported=(await VideoDecoder.isConfigSupported(config)).supported;
        if(!result.supported)return result;
        await new Promise((resolve,reject)=>{const decoder=new VideoDecoder({output(frame){result.decoded=true;result.width=frame.displayWidth;result.height=frame.displayHeight;document.getElementById('c').getContext('2d').drawImage(frame,0,0);frame.close();resolve()},error:reject});decoder.configure(config);decoder.decode(new EncodedVideoChunk({type:'key',timestamp:0,data:bytes}));decoder.flush().then(()=>{decoder.close();resolve()}).catch(reject)});
        return result;
        """
        webView.callAsyncJavaScript(script,arguments:["payload":payload],in:nil,in:.page){result in
            let object:[String:Any]
            switch result{case .success(let value):object=value as? [String:Any] ?? ["error":"invalid engine probe result"];case .failure(let error):object=["error":String(describing:type(of:error))]}
            if let data=try? JSONSerialization.data(withJSONObject:object,options:[.prettyPrinted,.sortedKeys]){try? data.write(to:self.output);print(String(decoding:data,as:UTF8.self))}
            NSApplication.shared.stop(nil)
        }
    }
}
guard CommandLine.arguments.count==3 else{fatalError("wk-probe INPUT_H264 OUTPUT_JSON")}
let application=NSApplication.shared;application.setActivationPolicy(.accessory)
let bytes=try Data(contentsOf:URL(fileURLWithPath:CommandLine.arguments[1]))
let probe=Probe(payload:bytes.base64EncodedString(),output:URL(fileURLWithPath:CommandLine.arguments[2]));probe.start()
DispatchQueue.main.asyncAfter(deadline:.now()+20){if !FileManager.default.fileExists(atPath:CommandLine.arguments[2]){try? Data("{\"error\":\"WKWebView probe timeout\"}".utf8).write(to:URL(fileURLWithPath:CommandLine.arguments[2]))};application.stop(nil)}
application.run()
