import bundleManager from '@ohos.bundle.bundleManager';

// 方案 C · 冰川白:浅色冰川渐变 + 半透明白卡 + 蓝色流线,全部静态渲染。
@Entry
@Component
struct Index {
  private readonly version: string = bundleManager.getBundleInfoForSelfSync(
    bundleManager.BundleFlag.GET_BUNDLE_INFO_DEFAULT
  ).versionName;

  private waves: CanvasRenderingContext2D = new CanvasRenderingContext2D(new RenderingContextSettings(true));

  private drawWaves(): void {
    const canvas = this.waves;
    const w = canvas.width;
    const h = canvas.height;
    canvas.clearRect(0, 0, w, h);
    for (let i = 0; i < 3; i++) {
      const y = h * (0.75 + 0.032 * i);
      canvas.beginPath();
      canvas.moveTo(0, y);
      canvas.bezierCurveTo(w * 0.38, y - 24, w * 0.42, y + 58, w, y - 32);
      canvas.strokeStyle = i === 1 ? 'rgba(92,168,250,0.4)' : 'rgba(92,168,250,0.2)';
      canvas.lineWidth = i === 1 ? 1.4 : 0.75;
      canvas.stroke();
    }
  }

  build() {
    Stack() {
      // 冰川底色渐变,172deg:#f7fbff → #e9f2fc → #eef5fd。
      Column()
        .width('100%')
        .height('100%')
        .linearGradient({
          angle: 172,
          colors: [['#F7FBFF', 0.0], ['#E9F2FC', 0.52], ['#EEF5FD', 1.0]]
        });

      // 右上霜白光晕。
      Column()
        .width(330)
        .height(330)
        .radialGradient({
          center: [110, 106],
          radius: 240,
          colors: [
            ['#F2FFFFFF', 0.0],
            ['#8CC6E0F8', 0.46],
            ['#00C6E0F8', 0.72]
          ]
        })
        .borderRadius(165)
        .blur(6)
        .position({ x: '68%', y: -190 });

      // 左下霜蓝光晕。
      Column()
        .width(300)
        .height(300)
        .radialGradient({
          center: [180, 180],
          radius: 216,
          colors: [
            ['#E6FFFFFF', 0.0],
            ['#80B2D4F6', 0.48],
            ['#00B2D4F6', 0.72]
          ]
        })
        .borderRadius(150)
        .blur(8)
        .position({ x: -110, y: '78%' });

      // 左中淡蓝光晕。
      Column()
        .width(200)
        .height(200)
        .radialGradient({
          center: [100, 100],
          radius: 140,
          colors: [
            ['#B3D6ECFC', 0.0],
            ['#00D6ECFC', 0.7]
          ]
        })
        .borderRadius(100)
        .blur(10)
        .position({ x: -80, y: '34%' });

      Canvas(this.waves)
        .width('100%')
        .height('100%')
        .onReady(() => this.drawWaves())
        .onAreaChange(() => this.drawWaves());

      // 中央半透明白卡与底部版本。
      Column() {
        Scroll() {
          Column() {
            Column() {
              Image($r('app.media.app_icon'))
                .width(88)
                .height(88)
                .borderRadius(22)
                .shadow({
                  radius: 30,
                  color: '#6B4678B4',
                  offsetX: 0,
                  offsetY: 12
                });
              Text('Vilox Agent')
                .fontSize(28)
                .fontWeight(600)
                .fontColor('#0E2138')
                .margin({ top: 22 });
              Text('在 Vilox Studio 选择这台设备\n测试期间请保持设备解锁')
                .fontSize(16)
                .lineHeight(26)
                .fontColor('#EB466080')
                .textAlign(TextAlign.Center)
                .margin({ top: 12 });
            }
            .alignItems(HorizontalAlign.Center)
            .padding({ top: 34, bottom: 30, left: 18, right: 18 })
            .width('100%')
            .borderRadius(30)
            .linearGradient({
              angle: 150,
              colors: [['#B8FFFFFF', 0.0], ['#61FFFFFF', 0.65], ['#61FFFFFF', 1.0]]
            })
            .backdropBlur(18)
            .border({ width: 1, color: '#D9FFFFFF' })
            .shadow({
              radius: 46,
              color: '#615484BC',
              offsetX: 0,
              offsetY: 20
            });
          }
          .justifyContent(FlexAlign.Center)
          .width('100%')
          .constraintSize({ minHeight: '100%' })
          .padding({ left: 28, right: 28, top: 24, bottom: 24 });
        }
        .layoutWeight(1)
        .width('100%');

        Text(`HarmonyOS · v${this.version}`)
          .fontSize(13)
          .fontColor('#E6607A98')
          .margin({ bottom: 32 });
      }
      .alignItems(HorizontalAlign.Center)
      .width('100%')
      .height('100%');
    }
    .width('100%')
    .height('100%')
    .expandSafeArea([SafeAreaType.SYSTEM], [SafeAreaEdge.TOP, SafeAreaEdge.BOTTOM]);
  }
}
