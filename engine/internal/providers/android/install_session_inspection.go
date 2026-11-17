package android

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

// This pattern only locates diagnostic bytes. It never supplies a completion
// receipt or changes the stricter platform finality parser.
var diagnosticSessionHeader = regexp.MustCompile(`^([ \t]*)Session[ \t]+([0-9]+):[^\r\n]*\r?$`)

func (p *Provider) InspectPreparationInstallation(ctx context.Context, r contracts.PreparationRecord, resource contracts.ResourceClosure, carrier contracts.Device) (providers.PreparationResult, error) {
	if resource.Kind != "package_install_session" {
		return providers.PreparationResult{}, nil
	}
	if resource.OwnerID != r.PreparationID || resource.DeviceID != r.DeviceID || resource.ResourceID != r.PreparationID+":package_install_session" {
		return providers.PreparationResult{}, errors.New("PREPARATION_RESOURCE_OWNER_MISMATCH")
	}
	if carrier.DeviceID != r.DeviceID || carrier.Platform != r.BaseDevice.Platform || carrier.Kind != r.BaseDevice.Kind || carrier.PlatformIdentityRef != r.BaseDevice.PlatformIdentityRef {
		return providers.PreparationResult{}, errors.New("PREPARATION_CARRIER_IDENTITY_MISMATCH")
	}
	if _, err := p.preparationTransport(r); err != nil {
		return providers.PreparationResult{}, err
	}
	session := providers.BindingString(r, "installSessionId")
	if strings.HasPrefix(providers.BindingString(r, "installCommitReceipt"), "package-session-commit:"+session+":") {
		return providers.PreparationResult{}, nil
	}
	boot := providers.BindingString(r, "androidInstallBootIdentity")
	user := providers.BindingString(r, "androidUserId")
	dump, transport, err := p.readInstallSessions(ctx, carrier, boot, user, session)
	if err != nil {
		return providers.PreparationResult{}, err
	}
	observation := installSessionObservation(string(dump), session)
	observation["bootIdentity"] = boot
	observation["userId"] = user
	observation["transportId"] = transport.id
	observation["checkedAt"] = providers.PreparationTime()
	return providers.PreparationResult{Binding: map[string]any{"androidInstallSessionObservation": observation}}, nil
}

func installSessionObservation(dump, session string) map[string]any {
	sections := []string{}
	formats := []string{}
	seenFormats := map[string]bool{}
	records := []map[string]any{}
	mentions := []string{}
	mentionBytes := 0
	mentionsTruncated := false
	sessionToken := regexp.MustCompile(`(^|[^0-9])` + regexp.QuoteMeta(session) + `($|[^0-9])`)
	section := ""
	lines := strings.SplitAfter(dump, "\n")
	for i, line := range lines {
		text := strings.TrimSuffix(line, "\n")
		if sessionToken.MatchString(text) {
			kept, truncated := boundedInstallDiagnostic(text, (8<<10)-mentionBytes)
			if kept != "" {
				mentions = append(mentions, kept)
				mentionBytes += len(kept)
			}
			mentionsTruncated = mentionsTruncated || truncated
		}
		trimmed := strings.TrimSpace(text)
		if strings.HasSuffix(trimmed, "install sessions:") {
			section = text
			sections = append(sections, text)
		}
		header := diagnosticSessionHeader.FindStringSubmatch(text)
		if len(header) == 0 {
			continue
		}
		format := header[1] + "Session <id>:"
		if !seenFormats[format] {
			formats = append(formats, format)
			seenFormats[format] = true
		}
		if header[2] != session {
			continue
		}
		end := i + 1
		for end < len(lines) {
			next := strings.TrimSuffix(lines[end], "\n")
			if diagnosticSessionHeader.MatchString(next) || len(next) > 0 && next[0] != ' ' && next[0] != '\t' && strings.TrimSpace(next) != "" {
				break
			}
			end++
		}
		raw := strings.Join(lines[i:end], "")
		kept, truncated := boundedInstallDiagnostic(raw, 64<<10)
		records = append(records, map[string]any{"section": section, "raw": kept, "byteCount": len(raw), "truncated": truncated})
	}
	observation := map[string]any{"sessionId": session, "sectionHeaders": sections, "sessionHeaderFormats": formats, "records": records, "found": len(records) > 0, "sessionMentions": mentions, "sessionMentionsTruncated": mentionsTruncated}
	if _, err := finalizedInstallSession(dump, session); err != nil {
		observation["finalParserError"] = err.Error()
	}
	return observation
}

// Command diagnostics are retained with the effect's own receipt checkpoint;
// they are not proof that the platform completed or rejected installation.
func installCommitDiagnostic(out []byte, err error) map[string]any {
	diagnostic := map[string]any{"observedAt": providers.PreparationTime()}
	var failure *providers.CommandError
	stdout, stderr := string(out), ""
	if errors.As(err, &failure) {
		diagnostic["commandError"] = failure.Error()
		diagnostic["exitCode"] = failure.ExitCode
		diagnostic["outputComplete"] = failure.OutputComplete
		if failure.ContextErr != nil {
			diagnostic["contextError"] = failure.ContextErr.Error()
		}
		if failure.Signal != nil {
			diagnostic["signal"] = failure.Signal.String()
		}
		stdout, stderr = string(failure.Stdout), string(failure.Stderr)
	} else if err != nil {
		diagnostic["commandError"] = err.Error()
	} else {
		diagnostic["commandError"] = "ANDROID_INSTALL_COMMIT_OUTPUT_UNRECOGNIZED"
		diagnostic["outputComplete"] = true
	}
	diagnostic["stdout"], diagnostic["stdoutTruncated"] = boundedInstallDiagnostic(stdout, 8<<10)
	diagnostic["stderr"], diagnostic["stderrTruncated"] = boundedInstallDiagnostic(stderr, 8<<10)
	return diagnostic
}

func boundedInstallDiagnostic(raw string, limit int) (string, bool) {
	if len(raw) <= limit {
		return raw, false
	}
	return strings.ToValidUTF8(raw[:limit], ""), true
}
