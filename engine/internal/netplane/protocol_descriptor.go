package netplane

import "context"

func (n *Netplane) currentDescriptor(ctx context.Context) (string, error) {
	if n.Descriptors == nil {
		return "", nil
	}
	return n.Descriptors.CurrentDescriptor(ctx)
}

func (n *Netplane) descriptorForMessage(ctx context.Context, message string) (string, error) {
	if n.Descriptors == nil || message == "" {
		return "", nil
	}
	return n.Descriptors.DescriptorForMessage(ctx, message)
}

// descriptorOrMessage prefers the current source closure for the exact message
// and keeps an explicit frozen descriptor for already-saved mocks when the
// current source does not contain that message.
func (n *Netplane) descriptorOrMessage(ctx context.Context, message, explicit string) (string, error) {
	current, err := n.descriptorForMessage(ctx, message)
	if err != nil {
		return "", err
	}
	if current != "" {
		return current, nil
	}
	return explicit, nil
}
