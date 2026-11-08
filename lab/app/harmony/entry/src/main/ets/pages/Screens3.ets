// Real platform surfaces for the Lab rendering, components, media and startup cases.

@Component
export struct RenderScreen {
  @State customTaps: number = 0;
  private drawing: CanvasRenderingContext2D = new CanvasRenderingContext2D(new RenderingContextSettings(true));

  draw(): void {
    const width = this.drawing.width;
    const height = this.drawing.height;
    const centerX = width / 2;
    const centerY = height / 2;
    this.drawing.clearRect(0, 0, width, height);
    this.drawing.fillStyle = '#E8EFFA';
    this.drawing.fillRect(0, 0, width, height);
    this.drawing.fillStyle = this.customTaps % 2 === 0 ? '#2563EB' : '#C2410C';
    this.drawing.beginPath();
    if (this.customTaps % 2 === 0) {
      this.drawing.arc(centerX, centerY, 70, 0, Math.PI * 2);
    } else {
      this.drawing.rect(centerX - 70, centerY - 70, 140, 140);
    }
    this.drawing.fill();
    this.drawing.fillStyle = '#FFFFFF';
    this.drawing.font = 'bold 18px sans-serif';
    this.drawing.textAlign = 'center';
    this.drawing.textBaseline = 'middle';
    this.drawing.fillText('Tap canvas', centerX, centerY - 14);
    this.drawing.fillText(this.customTaps.toString(), centerX, centerY + 16);
  }

  tapCanvas(event: ClickEvent): void {
    const x = event.x - this.drawing.width / 2;
    const y = event.y - this.drawing.height / 2;
    const inside = this.customTaps % 2 === 0 ? x * x + y * y <= 70 * 70 : Math.abs(x) <= 70 && Math.abs(y) <= 70;
    if (!inside) { return; }
    this.customTaps++;
    this.draw();
  }

  build() {
    Scroll() {
      Column({ space: 12 }) {
        Text('The shape and label below are drawn into one Canvas. Tap its center.').width('100%')
        // The canvas has one identity. Its painted shapes are not semantic children.
        Canvas(this.drawing).width('100%').height(260).id('lab-render-surface')
          .onReady(() => { this.draw(); })
          .onClick((event: ClickEvent) => { this.tapCanvas(event); })
        Text('Custom taps: ' + this.customTaps).id('lab-render-taps')
        Button('Reset canvas').id('lab-render-reset').onClick(() => { this.customTaps = 0; this.draw(); })
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%').id('lab-render-scroll')
  }
}

@Component
export struct ComponentsScreen {
  @State activeTab: number = 0;
  @State activeBanner: number = 0;
  @State items: number[] = [0, 1, 2];
  @State loadingItems: boolean = false;
  @State showOptions: boolean = false;
  @State sheetSelection: string = 'none';
  private bannerController: SwiperController = new SwiperController();
  private itemTimer: number = -1;
  private bannerPages: number[] = [0, 1, 2];
  private sheetOptions: number[] = [0, 1, 2];

  aboutToDisappear(): void {
    if (this.itemTimer >= 0) { clearTimeout(this.itemTimer); this.itemTimer = -1; }
  }

  loadItems(): void {
    if (this.loadingItems) { return; }
    this.loadingItems = true;
    this.itemTimer = setTimeout(() => {
      const next = this.items.length;
      this.items = this.items.concat([next, next + 1, next + 2]);
      this.loadingItems = false;
      this.itemTimer = -1;
    }, 300);
  }

  @Builder tabLabel(index: number) {
    Text('Tab ' + index).padding(12).id('lab-components-tab-' + index)
  }

  @Builder sheetContent() {
    Column({ space: 12 }) {
      Text('Choose an option').fontSize(20)
      ForEach(this.sheetOptions, (index: number) => {
        Button('Option ' + index).width('100%').id('lab-components-sheet-option-' + index)
          .onClick(() => { this.sheetSelection = 'Option ' + index; this.showOptions = false; })
      }, (index: number) => index.toString())
    }.padding(20).width('100%').id('lab-components-sheet')
  }

  build() {
    Scroll() {
      Column({ space: 12 }) {
        Tabs({ barPosition: BarPosition.Start, index: this.activeTab }) {
          TabContent() {
            Text('Native tab content 0').width('100%').height('100%').textAlign(TextAlign.Center)
              .backgroundColor('#DBEAFE')
          }.tabBar(this.tabLabel(0))
          TabContent() {
            Text('Native tab content 1').width('100%').height('100%').textAlign(TextAlign.Center)
              .backgroundColor('#DCFCE7')
          }.tabBar(this.tabLabel(1))
        }.height(140).width('100%').id('lab-components-tabs')
          .onChange((index: number) => { this.activeTab = index; })
        Text('Tab: ' + this.activeTab).id('lab-components-tab-result')
        Swiper(this.bannerController) {
          ForEach(this.bannerPages, (index: number) => {
            Stack({ alignContent: Alignment.BottomStart }) {
              Image($rawfile('lab-poster.png')).width('100%').height('100%').objectFit(ImageFit.Contain)
              Text('Banner ' + index).fontColor(Color.White).backgroundColor('#CC172554').padding(8).margin(8)
            }.width('100%').height('100%').backgroundColor(index === 0 ? '#DBEAFE' : index === 1 ? '#DCFCE7' : '#FFEDD5')
              .id('lab-banner-page-' + index)
          }, (index: number) => index.toString())
        }.width('100%').height(180).autoPlay(false).loop(true).duration(250).indicator(true)
          .id('lab-components-banner').onChange((index: number) => { this.activeBanner = index; })
        Button('Next banner').id('lab-banner-next').onClick(() => { this.bannerController.showNext(); })
        Text('Banner: ' + this.activeBanner).id('lab-banner-result')
        Button('Load items').id('lab-components-load').enabled(!this.loadingItems).onClick(() => { this.loadItems(); })
        Text('Items: ' + this.items.length).id('lab-components-items')
        Button('Open sheet').id('lab-components-open-sheet').onClick(() => { this.showOptions = true; })
          .bindSheet($$this.showOptions, this.sheetContent(), {
            height: 300,
            onDisappear: () => { this.showOptions = false; },
          })
        Text('Sheet: ' + this.sheetSelection).id('lab-components-sheet-result')
        List() {
          ForEach(this.items, (index: number) => {
            ListItem() {
              Text('Item ' + index).height(40).width('100%').padding({ left: 12 })
                .backgroundColor(index % 2 === 0 ? '#F1F5F9' : '#FFFFFF').id('lab-components-item-' + index)
            }
          }, (index: number) => index.toString())
        }.width('100%').height(this.items.length * 40).id('lab-components-list')
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%').id('lab-components-scroll')
  }
}

@Component
export struct MediaScreen {
  @State imageRevision: number = 0;
  @State brokenImage: boolean = false;
  @State imageStatus: string = 'loading';
  @State videoStatus: string = 'loading';
  @State videoProgress: string = 'zero';
  @StorageProp('labForeground') @Watch('onForegroundChanged') foreground: boolean = true;
  private videoController: VideoController = new VideoController();

  onForegroundChanged(): void {
    if (!this.foreground && this.videoStatus === 'playing') { this.videoController.pause(); }
  }

  aboutToDisappear(): void {
    this.videoController.pause();
    this.videoController.stop();
    // The native Video owns its player and releases it when this component is removed.
  }

  loadImage(broken: boolean): void {
    this.imageStatus = 'loading';
    this.brokenImage = broken;
    this.imageRevision++;
  }

  build() {
    Scroll() {
      Column({ space: 12 }) {
        ForEach([this.imageRevision], (revision: number) => {
          // Invalid PNG bytes exercise the real Image decoder's error callback.
          Image(this.brokenImage ? 'data:image/png;base64,bm90LWEtcG5n' : $rawfile('lab-poster.png'))
            .width('100%').height(160).objectFit(ImageFit.Contain).id('lab-media-image')
            .onComplete((event) => {
              if (revision === this.imageRevision && event?.loadingStatus === 1) { this.imageStatus = 'ready'; }
            })
            .onError(() => { if (revision === this.imageRevision) { this.imageStatus = 'error'; } })
        }, (revision: number) => revision.toString())
        Row({ space: 8 }) {
          Button('Load image').id('lab-media-image-load').onClick(() => { this.loadImage(false); })
          Button('Break image').id('lab-media-image-break').onClick(() => { this.loadImage(true); })
        }
        Text('Image: ' + this.imageStatus).id('lab-media-image-state')
        Video({ src: $rawfile('lab-clip.mp4'), controller: this.videoController })
          .width('100%').height(180).controls(false).autoPlay(false).loop(false).muted(true)
          .objectFit(ImageFit.Contain).id('lab-media-video')
          .onPrepared(() => { this.videoStatus = 'ready'; })
          .onStart(() => {
            this.videoStatus = 'playing';
            if (!this.foreground) { this.videoController.pause(); }
          })
          .onPause(() => { this.videoStatus = 'paused'; })
          .onFinish(() => { this.videoStatus = 'ended'; })
          .onError(() => { this.videoStatus = 'error'; })
          .onUpdate((progress: PlaybackInfo) => { if (progress.time > 0) { this.videoProgress = 'started'; } })
        Row({ space: 8 }) {
          Button('Play video').id('lab-media-play')
            .enabled(this.foreground && (this.videoStatus === 'ready' || this.videoStatus === 'paused' || this.videoStatus === 'ended'))
            .onClick(() => { this.videoController.start(); })
          Button('Pause video').id('lab-media-pause').enabled(this.videoStatus === 'playing')
            .onClick(() => { this.videoController.pause(); })
        }
        Text('Video: ' + this.videoStatus).id('lab-media-video-state')
        Text('Video progress: ' + this.videoProgress).id('lab-media-progress')
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%').id('lab-media-scroll')
  }
}

@Component
export struct StartupScreen {
  autoStart: boolean = false;
  @State startupStatus: string = 'ready';
  private startupTimer: number = -1;

  aboutToAppear(): void { if (this.autoStart) { this.startSplash(); } }

  aboutToDisappear(): void { this.cancelTimer(); }

  cancelTimer(): void {
    if (this.startupTimer >= 0) { clearTimeout(this.startupTimer); this.startupTimer = -1; }
  }

  startSplash(): void {
    this.cancelTimer();
    this.startupStatus = 'showing';
    this.startupTimer = setTimeout(() => { this.startupStatus = 'completed'; this.startupTimer = -1; }, 2000);
  }

  build() {
    Stack() {
      Scroll() {
        Column({ space: 16 }) {
          Text('App startup flow. This is an in-app splash, not the OS launch window.').width('100%')
          Button('Start splash').id('lab-startup-start').onClick(() => { this.startSplash(); })
          Text('Startup: ' + this.startupStatus).id('lab-startup-state')
          Text('Main content').fontSize(24).id('lab-startup-content')
        }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
      }.height('100%')
      if (this.startupStatus === 'showing') {
        Column({ space: 24 }) {
          Text('Vilox Lab').fontSize(32).fontWeight(FontWeight.Bold).fontColor(Color.White)
          Text('App startup splash').fontColor(Color.White)
          Button('Skip').id('lab-startup-skip').onClick(() => { this.cancelTimer(); this.startupStatus = 'skipped'; })
        }.width('100%').height('100%').justifyContent(FlexAlign.Center).backgroundColor('#172554')
          .id('lab-startup-overlay').hitTestBehavior(HitTestMode.Default).onClick(() => {})
      }
    }.width('100%').height('100%')
  }
}
