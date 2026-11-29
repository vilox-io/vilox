import {
  Component,
  DisplayRotation,
  InputTextMode,
  On,
  Point,
  PointerMatrix,
  UIEventObserver,
  UiWindow,
  WindowFilter
} from '@kit.TestKit';

// The installed API24 SDK omitted the API26 complete-layout declaration.
// Repeat the Driver surface used by DirectUiTest while adding that one method;
// the API24 Runner selects the extension backend and never invokes this path.
declare module '@ohos.UiTest' {
  interface Driver {
    createUIEventObserver(): UIEventObserver;
    findWindow(filter: WindowFilter): Promise<UiWindow>;
    findComponents(on: On): Promise<Array<Component>>;
    getDisplaySize(displayId: number): Promise<Point>;
    getDisplayRotation(displayId: number): Promise<DisplayRotation>;
    click(x: number, y: number): Promise<void>;
    longClickAt(point: Point, duration?: number): Promise<void>;
    doubleClickAt(point: Point): Promise<void>;
    inputText(point: Point, text: string, mode: InputTextMode): Promise<void>;
    pressBack(): Promise<void>;
    pressHome(): Promise<void>;
    triggerKey(code: number): Promise<void>;
    triggerCombineKeys(first: number, second: number, third?: number): Promise<void>;
    swipe(x1: number, y1: number, x2: number, y2: number, speed?: number): Promise<void>;
    drag(x1: number, y1: number, x2: number, y2: number, speed?: number): Promise<void>;
    screenCap(savePath: string, displayId?: number): Promise<boolean>;
    injectMultiPointerAction(matrix: PointerMatrix, speed?: number): Promise<boolean>;
    dumpLayout(savePath: string, displayId: number): Promise<boolean>;
  }
}
