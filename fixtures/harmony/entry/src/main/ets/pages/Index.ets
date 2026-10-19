@Entry
@Component
struct Index {
  @State username: string = '';
  @State password: string = '';
  @State greeting: string = '请登录';
  @State count: number = 0;
  @State gestureCount: number = 0;
  @State activeContact: number = 0;
  @State submitCount: number = 0;
  build() {
    Column({ space: 12 }) {
      Text('VILOX · 干净校准 App').fontSize(24);
      TextInput({ placeholder: '账号', text: this.username }).id('username').onChange((value: string) => { this.username = value; }).onSubmit(() => { this.submitCount++; });
      TextInput({ placeholder: '密码', text: this.password }).type(InputType.Password).id('password').onChange((value: string) => { this.password = value; });
      Button('登录').id('login').onClick(() => { this.greeting = '你好，林同学'; });
      Text(this.greeting).id('greeting').fontSize(20);
      Text('普通会员').id('badge').fontSize(18);
      Text(String(this.count)).id('counter').fontSize(24);
      Button('校准点击').id('increment').onClick(() => { this.count++; });
      Text(this.username).id('probeText');
      Text(String(this.submitCount)).id('submitCount');
      Text(String(this.gestureCount)).id('gestureCount');
      Text(String(this.activeContact)).id('activeContact');
      Column() { Text('原生手势校准区域'); }.id('gesturePad').width('100%').height(96).backgroundColor('#dae7ff')
        .gesture(PanGesture({ direction: PanDirection.All, distance: 1 })
          .onActionStart(() => { this.activeContact = 1; })
          .onActionEnd(() => { this.activeContact = 0; this.gestureCount++; })
          .onActionCancel(() => { this.activeContact = 0; }));
    }.padding(32).width('100%').height('100%');
  }
}
