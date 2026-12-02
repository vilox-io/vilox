package orchestrator

import (
	"dev.vilox/engine/internal/contracts"
)

func Verdict(a contracts.Attempt) contracts.Verdict {
	v := contracts.Verdict{Headline: "pass", ExitCode: 0, Reasons: []string{}, Flags: []string{}}
	validFail, missing, business, allSkip := false, false, false, len(a.Checks) > 0
	disconnected := false
	for _, failure := range a.AuthorFailures {
		if failure.Code == "DEVICE_DISCONNECTED" {
			disconnected = true
			break
		}
	}
	for _, c := range a.Checks {
		if c.Status != "skip" {
			allSkip = false
		}
		if !c.Required {
			if c.Status == "fail" {
				v.Flags = append(v.Flags, "optional_check_failed")
			}
			continue
		}
		if c.Status == "fail" && !c.AfterUnknownInput {
			validFail = true
		}
		if c.Status != "pass" {
			missing = true
		}
		if c.Status == "pass" && c.Method == "deterministic" && (c.Source == "ui" || c.Source == "network" || c.Source == "visual" || c.Source == "backend") && !c.AfterUnknownInput && len(c.EvidenceRefs) > 0 {
			business = true
		}
	}
	unknown := ""
	for _, i := range a.Inputs {
		if i.Settlement == "interrupted" || i.Settlement == "running" {
			unknown = i.ErrorCode
			if unknown == "" {
				unknown = "INPUT_NOT_SETTLED"
			}
		}
	}
	if unknown != "" {
		v.Flags = append(v.Flags, "interrupted")
	}
	if a.Lifecycle == "cancelled" {
		v.Flags = append(v.Flags, "cancelled")
	}
	switch {
	case disconnected:
		v.Headline = "fail"
		v.ExitCode = 1
		v.Reasons = append(v.Reasons, "device_disconnected")
	case validFail:
		v.Headline = "fail"
		v.ExitCode = 1
		v.Reasons = append(v.Reasons, "required_check_failed")
	case unknown != "":
		v.Headline = "fail"
		v.ExitCode = 1
		v.Reasons = append(v.Reasons, unknown)
	case a.Lifecycle == "cancelled":
		v.Headline = "fail"
		v.ExitCode = 1
		v.Reasons = append(v.Reasons, "cancelled")
	case a.Lifecycle == "failed" || allSkip:
		v.Headline = "fail"
		v.ExitCode = 1
		v.Reasons = append(v.Reasons, "attempt_failed")
		if allSkip {
			v.Reasons = append(v.Reasons, "all_skipped")
		}
	case a.Lifecycle != "passed":
		v.Headline = "fail"
		v.ExitCode = 1
		v.Reasons = append(v.Reasons, "attempt_not_passed")
	case missing || !a.EvidenceComplete || !business:
		v.Headline = "fail"
		v.ExitCode = 1
		if missing {
			v.Reasons = append(v.Reasons, "required_check_missing_or_unverified")
		}
		if !business {
			v.Reasons = append(v.Reasons, "no_deterministic_business_check")
		}
		if !a.EvidenceComplete {
			v.Reasons = append(v.Reasons, "evidence_incomplete")
		}
	}
	return v
}
func FoldRetry(attempts []contracts.Attempt, allowFlaky bool) contracts.Verdict {
	if len(attempts) == 0 {
		return contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"no_attempts"}, Flags: []string{}}
	}
	last := attempts[len(attempts)-1].Verdict
	if last.Headline == "pass" {
		last.Flags = append([]string{}, last.Flags...)
		historicalFailure, recovered := false, false
		for _, attempt := range attempts[:len(attempts)-1] {
			historicalFailure = historicalFailure || attempt.Verdict.Headline == "fail"
			recovered = recovered || interruptedAttempt(attempt)
		}
		if historicalFailure {
			last.Headline = "flaky"
			last.ExitCode = 4
			if allowFlaky {
				last.ExitCode = 0
			}
			last.Flags = append(last.Flags, "historical_failure_retained")
		}
		if recovered {
			last.Flags = append(last.Flags, "recovered_after_interruption")
		}
	}
	return last
}
func Aggregate(vs []contracts.Verdict) contracts.Verdict {
	if len(vs) == 0 {
		return contracts.Verdict{Headline: "fail", ExitCode: 1, Reasons: []string{"no_cases"}, Flags: []string{}}
	}
	rank := map[string]int{"fail": 4, "flaky": 2, "pass": 1, "explored": 0}
	v := vs[0]
	flags := []string{}
	seen := map[string]bool{}
	for _, value := range vs {
		for _, flag := range value.Flags {
			if !seen[flag] {
				seen[flag] = true
				flags = append(flags, flag)
			}
		}
	}
	for _, x := range vs[1:] {
		if rank[x.Headline] > rank[v.Headline] {
			v = x
		}
	}
	reasons := []string{}
	seenReasons := map[string]bool{}
	for _, value := range vs {
		if value.Headline != v.Headline {
			continue
		}
		for _, reason := range value.Reasons {
			if !seenReasons[reason] {
				seenReasons[reason] = true
				reasons = append(reasons, reason)
			}
		}
	}
	v.Reasons = reasons
	v.Flags = flags
	return v
}
