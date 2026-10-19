package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// JournalChecksum binds the entire snapshot, including identity and fence. Every
// native implementation uses these UTF-8 byte-length-prefixed fields in this order.
// Optional booleans normalize to false. Entries sort by their ASCII input ID.
func JournalChecksum(p JournalProof) string {
	var b strings.Builder
	field := func(s string) { fmt.Fprintf(&b, "%d:", len([]byte(s))); b.WriteString(s) }
	for _, s := range []string{"vilox-journal-v1", p.JournalInstanceID, p.ProviderInstance, p.FenceEpoch, p.FenceSeq, strconv.FormatBool(p.Complete), strconv.FormatBool(p.AtomicFence), strconv.FormatBool(p.UniquePath), strconv.Itoa(len(p.Entries))} {
		field(s)
	}
	entries := append([]Receipt(nil), p.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].InputID < entries[j].InputID })
	for _, r := range entries {
		for _, s := range []string{r.InputID, r.PayloadHash, r.Epoch, r.ProviderInstance, r.JournalInstanceID, r.Seq, r.Outcome, r.Source, r.TerminalBasis, strconv.FormatBool(r.Partial), strconv.FormatBool(r.ActiveContact), r.At} {
			field(s)
		}
	}
	h := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(h[:])
}

func ValidateJournal(p JournalProof, d Device) error {
	if !p.Complete || !p.AtomicFence || !p.UniquePath || p.ProviderInstance != d.ProviderInstance || p.JournalInstanceID != d.JournalInstanceID || p.FenceEpoch != d.Epoch {
		return errors.New("JOURNAL_PROOF_INSUFFICIENT")
	}
	if len(p.Checksum) != 64 || p.Checksum != JournalChecksum(p) {
		return errors.New("JOURNAL_CHECKSUM_MISMATCH")
	}
	sequence, err := strconv.ParseUint(p.FenceSeq, 10, 64)
	if err != nil || len(p.Entries) > 10000 {
		return errors.New("JOURNAL_SEQUENCE_OR_CAPACITY_INVALID")
	}
	ids := map[string]bool{}
	for _, r := range p.Entries {
		seq, e := strconv.ParseUint(r.Seq, 10, 64)
		if r.InputID == "" || ids[r.InputID] || e != nil || seq == 0 || seq > sequence || r.Source != "device_journal" {
			return errors.New("JOURNAL_ENTRY_IDENTITY_INVALID")
		}
		ids[r.InputID] = true
		if e = Validate("Receipt", r); e != nil {
			return errors.New("JOURNAL_ENTRY_INVALID")
		}
	}
	return nil
}
