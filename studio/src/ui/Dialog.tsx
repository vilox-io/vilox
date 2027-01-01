import { Overlay, type DialogProps } from "./Drawer";

export type { DialogProps } from "./Drawer";

export function Dialog(props: DialogProps) {
  return <Overlay {...props} kind="dialog" />;
}
