import SwiftUI
import UIKit
@main struct ViloxFixtureApp:App {var body:some Scene{WindowGroup{FixtureView()}}}
struct FixtureLogin:Encodable{let username:String;let password:String}
struct FixtureUser:Decodable{let displayName:String;let label:String}
struct FixtureView:View{
    @State private var username=""
    @State private var password=""
    @State private var greeting="请登录"
    @State private var badge="普通会员"
    @State private var count=0
    @State private var gestureCount=0
    @State private var activeContact=0
    @State private var submitCount=0
    var body:some View{VStack(alignment:.leading,spacing:12){Text("VILOX · 干净校准 App").font(.title2.bold());TextField("账号",text:$username).textFieldStyle(.roundedBorder).accessibilityIdentifier("username").onSubmit { submitCount+=1 };SecureField("密码",text:$password).textFieldStyle(.roundedBorder).accessibilityIdentifier("password");Button("登录"){Task{await login()}}.buttonStyle(.borderedProminent).accessibilityIdentifier("login");Text(greeting).accessibilityIdentifier("greeting");Text(badge).accessibilityIdentifier("badge");Text(String(count)).accessibilityIdentifier("counter");Button("校准点击"){count+=1}.accessibilityIdentifier("increment");Text(username).accessibilityIdentifier("probeText");Text(String(submitCount)).accessibilityIdentifier("submitCount");Text(String(gestureCount)).accessibilityIdentifier("gestureCount");Text(String(activeContact)).accessibilityIdentifier("activeContact");NativeGesturePad { active, moved in activeContact=active;if moved { gestureCount+=1 } }.frame(height:96);Spacer()}.padding(24)}
    @MainActor private func login()async{guard let backend=ProcessInfo.processInfo.environment["VILOX_FIXTURE_BACKEND"],let url=URL(string:backend+"/login")else{greeting="你好，林同学";return};do{var request=URLRequest(url:url);request.httpMethod="POST";request.setValue("application/json",forHTTPHeaderField:"Content-Type");request.httpBody=try JSONEncoder().encode(FixtureLogin(username:username,password:password));request.timeoutInterval=5;let(data,response)=try await URLSession.shared.data(for:request);guard(response as? HTTPURLResponse)?.statusCode==200 else{greeting="测试后端账户不存在";return};let user=try JSONDecoder().decode(FixtureUser.self,from:data);greeting="你好，"+user.displayName;badge=user.label}catch{greeting="测试后端不可用"}}
}

struct NativeGesturePad:UIViewRepresentable {
    let report:(Int,Bool)->Void
    func makeUIView(context:Context)->NativeGestureView { let view=NativeGestureView();view.report=report;view.isAccessibilityElement=true;view.accessibilityIdentifier="gesturePad";view.accessibilityLabel="原生手势校准区域";view.backgroundColor=UIColor.systemBlue.withAlphaComponent(0.2);return view }
    func updateUIView(_ view:NativeGestureView,context:Context) { view.report=report }
}
final class NativeGestureView:UIView {
    var report:((Int,Bool)->Void)?
    private var origin=CGPoint.zero
    private var moved=false
    override func touchesBegan(_ touches:Set<UITouch>,with event:UIEvent?) { guard let touch=touches.first else{return};origin=touch.location(in:self);moved=false;report?(touches.count,false) }
    override func touchesMoved(_ touches:Set<UITouch>,with event:UIEvent?) { guard let touch=touches.first else{return};let point=touch.location(in:self);if abs(point.x-origin.x)+abs(point.y-origin.y)>12 { moved=true } }
    override func touchesEnded(_ touches:Set<UITouch>,with event:UIEvent?) { report?(0,moved) }
    override func touchesCancelled(_ touches:Set<UITouch>,with event:UIEvent?) { report?(0,false) }
}
