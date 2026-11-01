package bilibili

import (
	"dev.vilox/engine/internal/digest"
	"errors"
)

// DescriptorContext validates business meaning after the generic host has
// validated the immutable JSON object against its installed schema. Source is
// declared provenance; its digest binds the actual descriptor bytes.
func DescriptorContext(bundle DescriptorBundle) ([]byte, error) {
	if !bundle.Complete || len(bundle.Source.FailedModules) > 0 {
		return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_INCOMPLETE")
	}
	if bundle.Source.Reference == "" || bundle.Source.SHA256 != digest.Hash(bundle.Descriptor) {
		return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_IDENTITY_MISMATCH")
	}
	switch bundle.Source.Kind {
	case "bsr":
		if len(bundle.Source.Owners) == 0 {
			return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_SOURCE_INVALID")
		}
	case "bapis":
		if len(bundle.Source.Commit) != 40 && len(bundle.Source.Commit) != 64 {
			return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_SOURCE_INVALID")
		}
	case "desc":
	default:
		return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_SOURCE_INVALID")
	}
	if len(bundle.Descriptor) == 0 || len(bundle.Descriptor) > 16<<20 {
		return nil, errors.New("BILIBILI_DESCRIPTOR_CONTEXT_SIZE_INVALID")
	}
	if _, err := ImportDescriptor(bundle.Descriptor, bundle.Source.Reference); err != nil {
		return nil, err
	}
	return bundle.Descriptor, nil
}
