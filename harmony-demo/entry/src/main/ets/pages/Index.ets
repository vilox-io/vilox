@Entry
@Component
struct Index {
  @State value: string = ''
  @State changes: number = 0
  @State submitted: string = ''

  build() {
    Column({ space: 20 }) {
      Text('Vela input fixture').fontSize(28)
      TextInput({ text: this.value, placeholder: 'Enter test text' })
        .id('vela-input')
        .onChange((value: string) => {
          this.value = value
          this.changes += 1
        })
      Text('Value: ' + this.value).id('vela-echo')
      Text('Changes: ' + this.changes.toString()).id('vela-changes')
      Button('Submit').id('vela-submit').onClick(() => {
        this.submitted = this.value
      })
      Text('Submitted: ' + this.submitted).id('vela-submitted')
    }.width('100%').padding(24)
  }
}
