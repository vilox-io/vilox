package publish

import (
	"context"
	"errors"
)

var ErrArtifactPackageRegistryRequired = errors.New("PUBLISH_ARTIFACT_PACKAGE_REGISTRY_REQUIRED")
var ErrArtifactUploadNotImplemented = errors.New("PUBLISH_ARTIFACT_UPLOAD_NOT_IMPLEMENTED")

type PackageRegistryPublisher struct{}

func (PackageRegistryPublisher) Upload(context.Context, Project, Credential, Artifact) (PackageUpload, error) {
	return PackageUpload{}, ErrArtifactUploadNotImplemented
}

func ValidateArtifacts(artifacts []Artifact) error {
	if len(artifacts) == 0 {
		return nil
	}
	for _, artifact := range artifacts {
		if artifact.Name == "" || artifact.Version == "" || artifact.Path == "" {
			return errors.New("PUBLISH_ARTIFACT_INVALID")
		}
	}
	return ErrArtifactPackageRegistryRequired
}
