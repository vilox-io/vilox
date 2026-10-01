@Entry
@Component
struct Index {
  build() {
    Column({ space: 12 }) {
      Text('Vela Run')
        .fontSize(32)
        .fontWeight(FontWeight.Bold)
      Text('设备组件已安装')
        .fontSize(16)
        .fontColor('#667085')
    }
      .width('100%')
      .height('100%')
      .justifyContent(FlexAlign.Center)
      .alignItems(HorizontalAlign.Center)
  }
}
