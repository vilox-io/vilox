import http from '@ohos.net.http'
import webview from '@ohos.web.webview'
import { BusinessPage } from './BusinessPage'
import { ExecutionProbe } from './ExecutionProbe'

interface ContractResponse { message: string }
// Immutable rows; the Demo never changes the data source after construction.
class DemoRows implements IDataSource {
  totalCount(): number { return 80 }
  getData(index: number): number { return index }
  registerDataChangeListener(_listener: DataChangeListener): void {}
  unregisterDataChangeListener(_listener: DataChangeListener): void {}
}

@Entry
@Component
struct Index {
  @StorageLink('viloxDemoScenario') scenario: string = ''
  @State checked: boolean = false
  @State proxy: string = ''
  @State networkResult: string = 'Network: idle'
  @State value: string = ''
  @State submitted: string = ''
  @State taps: number = 0
  @State listsVisible: boolean = false
  @State hybridVisible: boolean = false
  @State businessVisible: boolean = false
  private webController: webview.WebviewController = new webview.WebviewController()
  @State confirmations: number = 0
  @State pinches: number = 0
  @State drops: number = 0
  private rows: number[] = Array.from({ length: 12 }, (_: undefined, index: number) => index)
  private repeatedRows: DemoRows = new DemoRows()

  @Builder
  listPane(side: string) {
    List({ space: 4 }) {
        LazyForEach(this.repeatedRows, (index: number) => {
          ListItem() {
          Text('Repeated row ' + index.toString())
            .id('vilox-' + side + '-row-' + index.toString())
            .fontSize(14).width('100%').padding({ top: 18, bottom: 18, left: 8, right: 8 })
            .backgroundColor('#FFFFFF').borderRadius(8)
          }
        }, (index: number) => index.toString())
    }.id('vilox-pane-' + side).width('48%').height(280)
      .cachedCount(2)
      .nestedScroll({ scrollForward: NestedScrollMode.SELF_ONLY, scrollBackward: NestedScrollMode.SELF_ONLY })
  }

  async sendRequest() {
    const parts: string[] = this.proxy.split(':')
    if (parts.length !== 2 || Number(parts[1]) < 1 || Number(parts[1]) > 65535) { this.networkResult = 'Network error: Proxy host:port required'; return }
    this.networkResult = 'Network: pending'
    const request = http.createHttp()
    try {
      const response = await request.request('http://vilox.invalid/contract', { method: http.RequestMethod.GET, usingProxy: { host: parts[0], port: Number(parts[1]), exclusionList: [] }, connectTimeout: 10000, readTimeout: 10000 })
      const body: ContractResponse = JSON.parse(response.result.toString()) as ContractResponse
      this.networkResult = 'Network: ' + body.message
    } catch (error) { this.networkResult = 'Network error: ' + String(error) }
    finally { request.destroy() }
  }

  build() {
    if (this.scenario.length > 0) {
      ExecutionProbe({ scenario: this.scenario })
    } else if (this.businessVisible) {
      BusinessPage({ back: () => { this.businessVisible = false } })
    } else if (this.hybridVisible) {
      Column() {
        Button('Back').id('vilox-close-hybrid').onClick(() => { this.hybridVisible = false })
        Web({ src: $rawfile('hybrid.html'), controller: this.webController }).id('vilox-hybrid-webview').width('100%').layoutWeight(1)
      }.width('100%').height('100%')
    } else if (this.listsVisible) {
      Scroll() {
        Column({ space: 20 }) {
          Button('Back').id('vilox-close-lists').onClick(() => { this.listsVisible = false })
          Text('Independent lists').fontSize(24).width('100%')
          Row({ space: 8 }) { this.listPane('left'); this.listPane('right') }.width('100%')
          Scroll() {
            Row() {
              ForEach([0, 1, 2, 3], (index: number) => {
                Text('Horizontal page ' + index.toString()).id('vilox-page-' + index.toString()).width(240).height(80).textAlign(TextAlign.Center)
              }, (index: number) => index.toString())
            }
          }.scrollable(ScrollDirection.Horizontal).id('vilox-horizontal').width('100%').height(80)
          Text('Pinch count: ' + this.pinches.toString()).id('vilox-pinch-result')
          Text('Gesture pad').id('vilox-gesture-pad').width('100%').height(180).textAlign(TextAlign.Center).backgroundColor('#DBEAFE')
            .gesture(PinchGesture().onActionEnd(() => { this.pinches += 1 }))
          Text('Drop count: ' + this.drops.toString()).id('vilox-drag-result')
          Row() {
            Text('Drag source').id('vilox-drag-source').width('50%').height(70).textAlign(TextAlign.Center)
              .gesture(PanGesture({ direction: PanDirection.Horizontal }).onActionEnd((event: GestureEvent) => { if (event.offsetX > 80) { this.drops += 1 } }))
            Text('Drop target').id('vilox-drag-target').width('50%').height(70).textAlign(TextAlign.Center)
          }.width('100%')
          Text('Each list scrolls independently.').padding({ bottom: 400 })
        }.width('100%').padding(20)
      }.id('vilox-nested-page').width('100%').height('100%')
    } else {
    Scroll() {
      Column({ space: 16 }) {
        Text('Vilox Demo')
          .id('vilox-title')
          .fontSize(28)
          .fontWeight(FontWeight.Bold)
          .fontColor('#182034')
          .width('100%')
        Text('Cross-platform provider contract')
          .id('vilox-subtitle')
          .fontSize(15)
          .fontColor('#667085')
          .width('100%')
        Button('Hybrid form').id('vilox-open-hybrid').onClick(() => {
          webview.WebviewController.setWebDebuggingAccess(true, 9222)
          this.hybridVisible = true
        })
        Button('Nested lists').id('vilox-open-lists').onClick(() => {
          this.getUIContext().getFocusController().clearFocus()
          this.listsVisible = true
        })
        Button('Business network').id('vilox-open-business').onClick(() => {
          this.getUIContext().getFocusController().clearFocus()
          this.businessVisible = true
        })
        TextInput({ text: this.value, placeholder: 'Enter test text' })
          .id('vilox-input')
          .fontSize(17)
          .height(52)
          .backgroundColor('#FFFFFF')
          .borderRadius(12)
          .onChange((value: string) => {
            this.value = value
          })
        Text('Value: ' + this.value)
          .id('vilox-echo')
          .fontSize(16)
          .fontColor('#40506A')
          .width('100%')
        Button('Submit')
          .id('vilox-submit')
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
          .id('vilox-submitted')
          .fontSize(16)
          .fontColor('#40506A')
          .width('100%')
        Button('Tap count: ' + this.taps.toString())
          .id('vilox-counter')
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
        Text('Dialog confirmations: ' + this.confirmations.toString()).id('vilox-dialog-result')
        Button('Open dialog').id('vilox-open-dialog').onClick(() => {
          this.getUIContext().getFocusController().clearFocus()
          this.getUIContext().showAlertDialog({
            title: 'Confirm action', message: 'The page stays unchanged until confirmation.',
            primaryButton: { value: 'Cancel', action: () => {} },
            secondaryButton: { value: 'Confirm', action: () => { this.confirmations += 1 } }
          })
        })
        Text('Scrollable fixtures')
          .fontSize(18)
          .fontWeight(FontWeight.Bold)
          .fontColor('#182034')
          .width('100%')
          .margin({ top: 8 })
        ForEach(this.rows, (index: number) => {
          Text('Fixture row ' + index.toString())
            .id('vilox-row-' + index.toString())
            .fontSize(16)
            .fontColor('#1E2A3E')
            .padding(16)
            .backgroundColor('#FFFFFF')
            .border({ width: 1, color: '#DEE3EC' })
            .borderRadius(12)
            .width('100%')
        }, (index: number) => index.toString())
        TextInput({ text: this.proxy, placeholder: 'Proxy host:port' }).id('vilox-proxy').onChange((value: string) => { this.proxy = value }).onSubmit(() => { this.getUIContext().getFocusController().clearFocus() })
        Text(this.networkResult).id('vilox-network-result')
        Button('Send request').id('vilox-network-send').onClick(() => { this.sendRequest() })
        Row() { Checkbox({ name: 'Enabled' }).id('vilox-toggle').select(this.checked).onChange((checked: boolean) => { this.checked = checked }); Text('Enabled') }
      }
      .width('100%')
      .padding({ left: 20, right: 20, top: 24, bottom: 32 })
    }
    .id('vilox-list')
    .scrollable(ScrollDirection.Vertical)
    .scrollBar(BarState.Auto)
    .backgroundColor('#F4F6FA')
    .width('100%')
    .height('100%')
    }
  }
}
