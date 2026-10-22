import { DemoNetworkClient, DemoHome, DemoProfile, DemoSearch } from './DemoNetwork'

@Component
export struct BusinessPage {
  back: () => void = () => {}
  @StorageLink('viloxDemoConnection') @Watch('configurationChanged') configuration: string = ''
  @State username: string = ''
  @State password: string = ''
  @State greeting: string = '未登录'
  @State badge: string = '—'
  @State query: string = ''
  @State count: string = 'Results: idle'
  @State results: string = ''
  @State empty: boolean = false
  @State status: string = 'Business: idle'
  @State pending: boolean = false
  private token: string = ''
  private generation: number = 0
  private active: DemoNetworkClient | undefined = undefined

  configurationChanged(): void {
    this.generation += 1
    if (this.active) { this.active.close(); this.active = undefined }
    this.token = ''; this.greeting = '未登录'; this.badge = '—'; this.count = 'Results: idle'; this.results = ''; this.empty = false; this.pending = false
  }

  aboutToDisappear(): void { this.configurationChanged() }

  async login(): Promise<void> {
    this.getUIContext().getFocusController().clearFocus()
    const generation = this.generation
    this.pending = true; this.status = 'Business: pending'
    try {
      const client = new DemoNetworkClient(this.configuration)
      this.active = client
      const token = await client.login(this.username, this.password)
      const home: DemoHome = await client.home(token)
      const profile: DemoProfile = await client.profile(token)
      if (generation === this.generation) { this.token = token; this.greeting = home.greeting; this.badge = profile.label; this.status = 'Business: ready' }
    } catch (error) {
      if (generation === this.generation) { this.token = ''; this.greeting = '未登录'; this.badge = '—'; this.status = 'Business error: request failed' }
    } finally { if (generation === this.generation) { if (this.active) { this.active.close(); this.active = undefined }; this.pending = false } }
  }

  async search(): Promise<void> {
    this.getUIContext().getFocusController().clearFocus()
    const generation = this.generation
    this.pending = true; this.empty = false; this.results = ''; this.count = 'Results: pending'; this.status = 'Business: pending'
    try {
      if (this.token === '') { throw new Error('Login required') }
      const client = new DemoNetworkClient(this.configuration)
      this.active = client
      const response: DemoSearch = await client.search(this.token, this.query)
      if (generation === this.generation) { this.count = 'Results: ' + response.total.toString(); this.empty = response.total === 0; this.results = response.items.map((item) => item.title).join('\n'); this.status = 'Business: ready' }
    } catch (error) {
      if (generation === this.generation) { this.count = 'Results: error'; this.status = 'Business error: request failed' }
    } finally { if (generation === this.generation) { if (this.active) { this.active.close(); this.active = undefined }; this.pending = false } }
  }

  build() {
    Scroll() {
      Column({ space: 16 }) {
        Button('Back').id('vilox-close-business').onClick(() => { this.back() })
        Text('Business network').fontSize(24).id('business-title')
        Text(this.status).id('business-status')
        TextInput({ text: this.username, placeholder: 'Fixture username' }).id('username').onChange((value: string) => { this.username = value })
        TextInput({ text: this.password, placeholder: 'Fixture password' }).type(InputType.Password).showPasswordIcon(false).id('password').onChange((value: string) => { this.password = value }).onSubmit(() => { this.getUIContext().getFocusController().clearFocus() })
        Button('Log in').id('login').enabled(!this.pending).onClick(() => { this.login() })
        Text(this.greeting).id('greeting')
        Text(this.badge).id('badge')
        TextInput({ text: this.query, placeholder: 'Search fixture catalog' }).id('search-input').onChange((value: string) => { this.query = value }).onSubmit(() => { this.getUIContext().getFocusController().clearFocus() })
        Button('Search').id('search-submit').enabled(!this.pending).onClick(() => { this.search() })
        Text(this.count).id('search-count')
        if (this.empty) { Text('没有找到结果').id('empty-state') }
        Text(this.results).id('search-results')
      }.width('100%').padding(20)
    }.width('100%').height('100%')
  }
}
