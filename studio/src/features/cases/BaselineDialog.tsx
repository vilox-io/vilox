import { Button, Dialog } from "../../ui";
import { BaselineReviewBody } from "./BaselineReviewBody";
import { useBaselineReview, type BaselineDialogProps } from "./useBaselineReview";

export function BaselineDialog(props: BaselineDialogProps) {
  const review = useBaselineReview(props);
  return (
    <Dialog
      open={props.open}
      onClose={props.onClose}
      title="基线候选审核"
      footer={<Button variant="secondary" onClick={props.onClose}>关闭</Button>}
    >
      <BaselineReviewBody review={review} />
    </Dialog>
  );
}

export type { BaselineDialogProps };
