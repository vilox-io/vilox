// Ordinary Demo UI: the executor has no knowledge of these scenarios or IDs.
@Component
export struct ExecutionProbe {
  @Prop @Watch('reset') scenario: string = ''
  @State private armed: boolean = false
  @State private phase: string = 'idle'
  @State private tick: number = 0
  @State private targetOffset: number = 0
  @State private pulseOffset: number = 0
  @State private targetEnabled: boolean = false
  @State private occluded: boolean = false
  @State private hits: number = 0
  @State private blockerHits: number = 0
  @State private earlyHits: number = 0
  private interval: number = -1
  private timeout: number = -1

  aboutToAppear(): void { this.reset() }
  aboutToDisappear(): void { this.stop() }

  private stop(): void {
    if (this.interval >= 0) { clearInterval(this.interval); this.interval = -1 }
    if (this.timeout >= 0) { clearTimeout(this.timeout); this.timeout = -1 }
    // Replacing the same animated property with a zero-duration update also
    // interrupts a pulse already in flight when the scene is removed.
    this.getUIContext().animateTo({ duration: 0 }, () => { this.pulseOffset = 0 })
  }

  private reset(): void {
    this.stop()
    this.armed = false
    this.phase = 'idle'
    this.tick = 0
    this.targetOffset = 0
    this.targetEnabled = false
    this.occluded = false
    this.hits = 0
    this.blockerHits = 0
    this.earlyHits = 0
  }

  private pulse(): void {
    this.tick += 1
    this.getUIContext().animateTo({ duration: 40, curve: Curve.Linear }, () => {
      this.pulseOffset = this.tick % 2 === 0 ? -40 : 40
    })
  }

  private arm(): void {
    this.phase = 'running'
    this.occluded = this.scenario === 'overlay'
    this.armed = true
    switch (this.scenario) {
      case 'unrelated_animation':
        this.pulse()
        this.interval = setInterval(() => { this.pulse() }, 40)
        break
      case 'moving_target':
        // Match the iOS probe: eighty real position changes over about 2 s.
        this.interval = setInterval(() => {
          this.tick += 1
          this.targetOffset = this.tick
          if (this.tick === 80) {
            clearInterval(this.interval)
            this.interval = -1
            this.phase = 'ready'
          }
        }, 25)
        break
      case 'delayed_enabled':
        this.timeout = setTimeout(() => {
          this.timeout = -1
          this.targetEnabled = true
          this.phase = 'ready'
        }, 2000)
        break
      case 'overlay':
        this.timeout = setTimeout(() => {
          this.timeout = -1
          this.occluded = false
          this.phase = 'ready'
        }, 2000)
        break
      default:
        this.phase = 'unknown_scenario'
    }
  }

  build() {
    Column({ space: 24 }) {
      Text('Execution probes').fontSize(28)
      Text(this.scenario).id('probe-scenario')
      Button('Arm').id('probe-arm').enabled(!this.armed).onClick(() => { this.arm() })
      Rect().fill(Color.Orange).width(48).height(24)
        .translate({ x: this.pulseOffset }).accessibilityLevel('no-hide-descendants')
      Text('Tick: ' + this.tick).id('probe-tick')
      Stack() {
        Button('Target').id('probe-target').width(180).height(56)
          .enabled(this.scenario !== 'delayed_enabled' || this.targetEnabled)
          .offset({ x: this.targetOffset })
          .onClick(() => {
            this.hits += 1
            if (this.scenario !== 'unrelated_animation' && this.phase !== 'ready') {
              this.earlyHits += 1
            }
          })
        if (this.occluded) {
          Button('Blocking overlay').id('probe-blocker').width(210).height(72)
            .backgroundColor(Color.Red).fontColor(Color.White)
            .onClick(() => { this.blockerHits += 1 })
        }
      }.width(340).height(88)
      Text('Hits: ' + this.hits).id('probe-hits')
      Text('Blocker hits: ' + this.blockerHits).id('probe-blocker-hits')
      Text('Early hits: ' + this.earlyHits).id('probe-early-hits')
      Text(this.phase).id('probe-phase')
      Blank()
    }.width('100%').height('100%').padding(24)
  }
}
