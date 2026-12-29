package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/vilox-io/vilox/engine/internal/casepkg"
	"github.com/vilox-io/vilox/engine/internal/model"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

// Reference lookups use the same frozen input tree as the case. A shared
// image is eligible only when the author has not required a platform variant.
func (c *cellRun) loadReference(review *rundir.Review, platformOnly bool) ([]byte, error) {
	root, err := os.OpenRoot(c.inputsRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	platforms := []string{string(c.device.Platform)}
	if !platformOnly {
		platforms = append(platforms, "")
	}
	for _, platform := range platforms {
		name, err := casepkg.ReferencePath(c.casePath, review.ReferenceKey, platform)
		if err != nil {
			return nil, err
		}
		review.ReferencePlatform = platform
		file, err := casepkg.OpenReference(root, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if errors.Is(err, fs.ErrInvalid) {
			return nil, errors.New("CASE_REFERENCE_IMAGE_INVALID")
		}
		if err != nil {
			return nil, err
		}
		pixels, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(pixels)
		review.ReferenceVersion = hex.EncodeToString(digest[:])
		return pixels, nil
	}
	return nil, nil
}

func (c *cellRun) prepareReference(ctx context.Context, outcome *stepOutcome, params map[string]any, refs []model.ReviewReference) ([]model.ReviewReference, error) {
	review := &rundir.Review{ReferenceKey: getString(params, "reference")}
	outcome.Review = review
	pixels, err := c.loadReference(review, getString(params, "referenceScope") == "platform")
	if err != nil {
		return nil, err
	}
	if len(pixels) == 0 {
		return refs, nil
	}
	outcome.ReferencePixels = pixels
	item, err := c.putEvidence("screenshot", pixels)
	if err != nil {
		return nil, err
	}
	return append(refs, model.ReviewReference{Role: "reference", EvidenceID: item.EvidenceID}), nil
}

func (c *cellRun) createReference(ctx context.Context, review *rundir.Review, id string) error {
	pixels, _, err := c.o.Evidence.ReadOwned(ctx, id, c.workspaceID)
	if err != nil {
		return err
	}
	_, review.ReferenceVersion, err = casepkg.SaveReference(ctx, c.workspace.Root, c.casePath, review.ReferenceKey, review.ReferencePlatform, "", pixels, true)
	if err == nil {
		review.ReferenceCreated = true
	}
	return err
}
