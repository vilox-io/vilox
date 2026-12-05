package bilibili

import (
	"errors"
)

// DescriptorContext accepts the descriptor bytes from an explicitly supplied
// bundle after the generic host has validated its schema.
func DescriptorContext(bundle DescriptorBundle) ([]byte, error) {
	if len(bundle.Descriptor) == 0 || len(bundle.Descriptor) > 16<<20 {
		return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_SIZE_INVALID")
	}
	if _, err := ImportDescriptor(bundle.Descriptor, bundle.Source.Reference); err != nil {
		return nil, err
	}
	return bundle.Descriptor, nil
}
