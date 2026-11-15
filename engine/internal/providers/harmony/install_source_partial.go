package harmony

import (
	"context"
	"dev.vilox/engine/internal/contracts"
)

// A partial source has no prepared worker. Its durable claim directory is the
// same one dispatch must acquire; a verified retirement claim closes dispatch
// without fabricating a job, ready record or installation result.
func partialInstallationSnapshot(b installSourceBinding, claim string, retired []byte) (installSourceSnapshot, error) {
	s := installSourceSnapshot{Binding: b, Outcome: "unknown"}
	if b.Stage == "prepared" || b.Stage == "start_submitted" || b.Stage == "ready" ||
		!sourceDirectoryIdentity(b.RootIdentity) || !sourceDirectoryIdentity(claim) ||
		!sourceLinesMatch(retired, "retired-v1", sourceNonce(b), sourceBaseHash(b.Plan), b.RootIdentity, claim) {
		return s, sourceRecordMismatch("retired")
	}
	s.Decision, s.DecisionHash = "retire", sourceHash(retired)
	s.Outcome, s.ProducerClosed = "retired_before_effect", true
	s.Proof = "harmony-install-source-retired:" + sourceNonce(b) + ":" + s.DecisionHash + ":before-prepared"
	s.Evidence = map[string][]byte{
		"claim/retired":   append([]byte{}, retired...),
		"producer.closed": []byte("gate-closed-before-prepared\n" + b.RootIdentity + "\n" + claim + "\n"),
	}
	return s, nil
}

// A launcher can fail after prepare but before publishing a worker identity.
// Close the original dispatch gate, then prove the worker never appeared. No
// installation result or synthetic ready/PID record is needed for that state.
func (p *Provider) inspectRetiredBeforeReadyOn(ctx context.Context, s installSourceSnapshot, records map[string][]byte, carrier contracts.Device) (installSourceSnapshot, error) {
	b := s.Binding
	if b.Stage != "prepared" || s.Decision != "retire" || s.DecisionHash == "" || len(s.Phases) != 0 || records["ready"] != nil || records["done"] != nil {
		return s, sourceRecordMismatch("retirement_before_ready")
	}
	terminal, claim := "claim/decision", ""
	if retired, ok := linesRecord(records["claim/retired"], 5); ok {
		terminal, claim = "claim/retired", retired[4]
	} else if owner, ok := linesRecord(records["claim/owner"], 8); ok {
		claim = owner[7]
	}
	if !sourceDirectoryIdentity(claim) {
		return s, sourceRecordMismatch("claim")
	}
	body := `set -eu
root=` + word(b.Root) + `
[ ! -L "$root" ] && [ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")" = ` + word(b.RootIdentity) + ` ]
[ -d "$root/claim" ] && [ ! -L "$root/claim" ] && [ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root/claim")" = ` + word(claim) + ` ]
[ -f "$root/` + terminal + `" ] && [ ! -L "$root/` + terminal + `" ]
[ "$(/bin/toybox sha256sum "$root/` + terminal + `" | /bin/toybox cut -d ' ' -f 1)" = ` + word(s.DecisionHash) + ` ]
for name in ready worker-owner worker done phase0.intent phase1.intent; do
  if [ -e "$root/$name" ] || [ -L "$root/$name" ]; then exit 1; fi
done
[ "$(/bin/toybox stat -c '%d:%i:%u:%g:%a' "$root")" = ` + word(b.RootIdentity) + ` ]
printf 'gate-closed-before-ready\n%s\n%s\n' ` + word(b.RootIdentity) + ` ` + word(claim)
	raw, err := p.installationShell(ctx, carrier, body)
	if err != nil {
		return s, err
	}
	if !sourceLinesMatch(raw, "gate-closed-before-ready", b.RootIdentity, claim) {
		return s, sourceRecordMismatch("producer")
	}
	s.Evidence, err = installationEvidence(records)
	if err != nil {
		return s, err
	}
	s.Evidence["producer.closed"] = append([]byte{}, raw...)
	s.Outcome, s.ProducerClosed = "retired_before_effect", true
	s.Proof = "harmony-install-source-retired:" + sourceNonce(b) + ":" + s.DecisionHash + ":before-ready"
	return s, nil
}
