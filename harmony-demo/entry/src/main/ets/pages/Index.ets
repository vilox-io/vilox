@Entry
@Component
struct Index {
  @State value: string = ''
  @State submitted: string = ''
  @State taps: number = 0
  private rows: number[] = Array.from({ length: 12 }, (_: undefined, index: number) => index)

  build() {
    Scroll() {
      Column({ space: 16 }) {
        Text('Vela Demo')
          .id('vela-title')
          .fontSize(28)
          .fontWeight(FontWeight.Bold)
          .fontColor('#182034')
          .width('100%')
        Text('Cross-platform provider contract')
          .id('vela-subtitle')
          .fontSize(15)
          .fontColor('#667085')
          .width('100%')
        TextInput({ text: this.value, placeholder: 'Enter test text' })
          .id('vela-input')
          .fontSize(17)
          .height(52)
          .backgroundColor('#FFFFFF')
          .borderRadius(12)
          .onChange((value: string) => {
            this.value = value
          })
        Text('Value: ' + this.value)
          .id('vela-echo')
          .fontSize(16)
          .fontColor('#40506A')
          .width('100%')
        Button('Submit')
          .id('vela-submit')
          .fontSize(16)
          .fontColor('#FFFFFF')
          .backgroundColor('#FB7299')
          .borderRadius(12)
          .width('100%')
          .height(52)
          .onClick(() => {
            this.submitted = this.value
            this.getUIContext().getFocusController().clearFocus()
          })
        Text('Submitted: ' + this.submitted)
          .id('vela-submitted')
          .fontSize(16)
          .fontColor('#40506A')
          .width('100%')
        Button('Tap count: ' + this.taps.toString())
          .id('vela-counter')
          .fontSize(16)
          .fontColor('#2459A6')
          .backgroundColor('#FFFFFF')
          .border({ width: 1, color: '#2459A6' })
          .borderRadius(12)
          .width('100%')
          .height(52)
          .onClick(() => {
            this.taps += 1
          })
        Text('Scrollable fixtures')
          .fontSize(18)
          .fontWeight(FontWeight.Bold)
          .fontColor('#182034')
          .width('100%')
          .margin({ top: 8 })
        ForEach(this.rows, (index: number) => {
          Text('Fixture row ' + index.toString())
            .id('vela-row-' + index.toString())
            .fontSize(16)
            .fontColor('#1E2A3E')
            .padding(16)
            .backgroundColor('#FFFFFF')
            .border({ width: 1, color: '#DEE3EC' })
            .borderRadius(12)
            .width('100%')
        }, (index: number) => index.toString())
      }
      .width('100%')
      .padding({ left: 20, right: 20, top: 24, bottom: 32 })
    }
    .id('vela-list')
    .scrollable(ScrollDirection.Vertical)
    .scrollBar(BarState.Auto)
    .backgroundColor('#F4F6FA')
    .width('100%')
    .height('100%')
  }
}
