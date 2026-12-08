package resources

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

func DecodeReference(body []byte) (Reference, error) {
	var reference Reference
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&reference); err != nil {
		return Reference{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Reference{}, errors.New("RESOURCE_REFERENCE_TRAILING_DATA")
	}
	if err := reference.Validate(); err != nil {
		return Reference{}, err
	}
	if reference.hasInlineContent() {
		reference.DefaultVersionPolicy = VersionFixed
	}
	return reference, nil
}
