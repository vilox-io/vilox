@Component
export struct ReadinessScreen {
  @State mode: string = 'unrelated';
  @State phase: string = 'idle';
  @State targetOffset: number = 0;
  @State hits: number = 0;
  @State early: number = 0;
  @State blocked: number = 0;
  private timer: number = -1;
  private movement: number = -1;
  private generation: number = 0;

  stop(): void {
    this.generation++;
    if (this.timer >= 0) { clearTimeout(this.timer); this.timer = -1; }
    if (this.movement >= 0) { clearInterval(this.movement); this.movement = -1; }
  }
  aboutToDisappear(): void { this.stop(); }
  start(): void {
    this.stop(); this.hits = 0; this.early = 0; this.blocked = 0;
    this.phase = 'running';
    const generation = this.generation;
    if (this.mode === 'moving') {
      // Move the layout position in real steps, as opposed to a render-only
      // transform whose accessibility bounds already report the final position.
      let step = 0;
      this.movement = setInterval(() => {
        if (this.generation !== generation) { return; }
        step++;
        this.targetOffset = 140 * (1 - step / 80);
        if (step === 80) {
          clearInterval(this.movement); this.movement = -1; this.phase = 'ready';
        }
      }, 25);
    } else if (this.mode !== 'unrelated') {
      this.targetOffset = 0;
      this.timer = setTimeout(() => { this.timer = -1; this.phase = 'ready'; }, 1800);
    }
  }
  build() {
    Scroll() {
      Column({ space: 8 }) {
        ForEach(['unrelated', 'moving', 'delayed', 'overlay'], (value: string) => {
          Button(value).id('lab-ready-mode-' + value).onClick(() => {
            this.stop(); this.mode = value; this.phase = 'idle'; this.targetOffset = value === 'moving' ? 140 : 0;
          })
        }, (value: string) => value)
        Button('Start episode').id('lab-ready-arm').onClick(() => { this.start(); })
        Text('Phase: ' + this.phase).id('lab-ready-phase')
        Row() {
          Stack({ alignContent: Alignment.TopStart }) {
            Button('Target').id('lab-ready-target').offset({ x: this.targetOffset })
              .enabled(this.phase !== 'idle' && (this.mode !== 'delayed' || this.phase === 'ready'))
              .onClick(() => { this.hits++; if (this.mode !== 'unrelated' && this.phase !== 'ready') { this.early++; } })
            if (this.mode === 'overlay' && this.phase === 'running') {
              Column().width('100%').height('100%').backgroundColor('#66000000')
                .id('lab-ready-blocker').onClick(() => { this.blocked++; })
            }
          }.width(260).height(64)
          if (this.mode === 'unrelated' && this.phase === 'running') {
            LoadingProgress().width(24).height(24).id('lab-ready-spinner')
          }
        }
        Text('Target hits: ' + this.hits).id('lab-ready-hits')
        Text('Early hits: ' + this.early).id('lab-ready-early')
        Text('Blocker hits: ' + this.blocked).id('lab-ready-blocker-hits')
      }.padding(16).width('100%').alignItems(HorizontalAlign.Start)
    }.height('100%')
  }
}
