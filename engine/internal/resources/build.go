package resources

import (
	"errors"
	"strings"
)

func validateBuildInput(input BuildInput) error {
	for _, value := range []string{input.Platform, input.Source, input.Build, input.Commit, input.Workspace} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("BUILD_INPUT_INVALID")
		}
	}
	if input.Commit != "" && !resourceCommitPattern.MatchString(input.Commit) {
		return errors.New("BUILD_INPUT_INVALID")
	}
	return nil
}
