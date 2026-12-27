package casepkg

import (
	"regexp"
	"strings"

	"github.com/Masterminds/semver"
	"github.com/vilox-io/vilox/engine/contracts"
)

var (
	dependencyIdentifierPattern   = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+)*$`)
	dependencyResourcePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	dependencyAliasPattern        = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)
	dependencyActionPattern       = regexp.MustCompile(`^[a-z][a-z0-9]*(?:\.[a-z][a-z0-9]*)+$`)
	dependencyConstraintSeparator = regexp.MustCompile(`(\S)\s+([<>=!^~])`)
)

func (dependency Dependency) Reference(parentSourceID string) contracts.CatalogEntryRef {
	sourceID := dependency.SourceID
	if sourceID == "" {
		sourceID = parentSourceID
	}
	version := ""
	if exact, ok := exactDependencyVersion(dependency.Version); ok {
		version = exact
	}
	return contracts.CatalogEntryRef{
		SourceID: sourceID,
		Kind:     dependency.Kind,
		EntryID:  dependency.ID,
		Version:  version,
		Revision: dependency.Revision,
	}
}

func (dependency Dependency) Accepts(version string) bool {
	if dependency.Version == "" {
		return true
	}
	parsed, err := semver.NewVersion(version)
	if err != nil {
		return false
	}
	constraint, err := parseDependencyConstraint(dependency.Version)
	if err != nil {
		return false
	}
	return constraint.Check(parsed)
}

func (dependency Dependency) clone() Dependency {
	copied := dependency
	if dependency.Actions != nil {
		copied.Actions = append([]string(nil), dependency.Actions...)
	}
	return copied
}

func cloneDependencies(dependencies []Dependency) []Dependency {
	if dependencies == nil {
		return nil
	}
	copied := make([]Dependency, len(dependencies))
	for index, dependency := range dependencies {
		copied[index] = dependency.clone()
	}
	return copied
}

func validateDependencies(dependencies []Dependency) error {
	seenRequirements := map[string]bool{}
	seenAliases := map[string]bool{}
	for _, dependency := range dependencies {
		if err := validateDependency(dependency); err != nil {
			return err
		}
		key := dependency.SourceID + "\x00" + dependency.Kind + "\x00" + dependency.ID
		if seenRequirements[key] {
			return invalid("CASE_DEPENDENCY_DUPLICATE", dependency.ID)
		}
		seenRequirements[key] = true
		if dependency.Kind == "resource" {
			alias := dependency.As
			if alias == "" {
				alias = dependency.ID
			}
			if seenAliases[alias] {
				return invalid("CASE_DEPENDENCY_ALIAS_DUPLICATE", alias)
			}
			seenAliases[alias] = true
		}
	}
	return nil
}

func validateDependency(dependency Dependency) error {
	switch dependency.Kind {
	case "plugin":
		if !dependencyIdentifierPattern.MatchString(dependency.ID) {
			return invalid("CASE_DEPENDENCY_ID_INVALID", dependency.ID)
		}
	case "resource":
		if !dependencyResourcePattern.MatchString(dependency.ID) {
			return invalid("CASE_DEPENDENCY_ID_INVALID", dependency.ID)
		}
	case "case":
		if !stableIDPattern.MatchString(dependency.ID) {
			return invalid("CASE_DEPENDENCY_ID_INVALID", dependency.ID)
		}
	default:
		return invalid("CASE_DEPENDENCY_KIND_INVALID", dependency.Kind)
	}
	if dependency.SourceID != "" && !dependencyIdentifierPattern.MatchString(dependency.SourceID) {
		return invalid("CASE_DEPENDENCY_SOURCE_INVALID", dependency.SourceID)
	}
	if dependency.Version != "" {
		if _, err := parseDependencyConstraint(dependency.Version); err != nil {
			return invalid("CASE_DEPENDENCY_VERSION_INVALID", dependency.Version)
		}
	}
	if dependency.Kind != "resource" {
		if dependency.Policy != "" {
			return invalid("CASE_DEPENDENCY_POLICY_INVALID", dependency.Policy)
		}
		if dependency.As != "" {
			return invalid("CASE_DEPENDENCY_ALIAS_INVALID", dependency.As)
		}
	} else {
		switch dependency.Policy {
		case "", "fixed", "track-branch", "follow-build":
		default:
			return invalid("CASE_DEPENDENCY_POLICY_INVALID", dependency.Policy)
		}
		if dependency.As != "" && dependency.As != dependency.ID && !dependencyAliasPattern.MatchString(dependency.As) {
			return invalid("CASE_DEPENDENCY_ALIAS_INVALID", dependency.As)
		}
	}
	if dependency.Kind != "plugin" {
		if len(dependency.Actions) != 0 {
			return invalid("CASE_DEPENDENCY_ACTION_INVALID", dependency.Actions[0])
		}
		return nil
	}
	seenActions := map[string]bool{}
	for _, action := range dependency.Actions {
		if !dependencyActionPattern.MatchString(action) {
			return invalid("CASE_DEPENDENCY_ACTION_INVALID", action)
		}
		if seenActions[action] {
			return invalid("CASE_DEPENDENCY_ACTION_DUPLICATE", action)
		}
		seenActions[action] = true
	}
	return nil
}

func parseDependencyConstraint(value string) (*semver.Constraints, error) {
	constraint, err := semver.NewConstraint(value)
	if err == nil {
		return constraint, nil
	}
	normalized := dependencyConstraintSeparator.ReplaceAllString(value, "$1,$2")
	if normalized == value {
		return nil, err
	}
	return semver.NewConstraint(normalized)
}

func exactDependencyVersion(value string) (string, bool) {
	if value == "" || strings.TrimSpace(value) != value {
		return "", false
	}
	parsed, err := semver.NewVersion(value)
	if err != nil || parsed.String() != value {
		return "", false
	}
	return value, true
}
