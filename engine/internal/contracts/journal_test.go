package contracts

import (
	"encoding/json"
	"os"
	"testing"
)

func TestJournalSnapshotChecksumBindsFenceAndEveryReceipt(t *testing.T) {
	raw, err := os.ReadFile("../../../contracts/journal-checksum.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		Proof JournalProof `json:"proof"`
	}
	if err = json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	d := Device{ProviderInstance: vector.Proof.ProviderInstance, JournalInstanceID: vector.Proof.JournalInstanceID, Epoch: vector.Proof.FenceEpoch}
	if err = ValidateJournal(vector.Proof, d); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*JournalProof){
		"receipt changed":    func(p *JournalProof) { p.Entries[0].TerminalBasis = "invented" },
		"receipt missing":    func(p *JournalProof) { p.Entries = p.Entries[:1] },
		"fence changed":      func(p *JournalProof) { p.FenceSeq = "10" },
		"false completeness": func(p *JournalProof) { p.Complete = false },
	} {
		t.Run(name, func(t *testing.T) {
			var copy struct {
				Proof JournalProof `json:"proof"`
			}
			json.Unmarshal(raw, &copy)
			mutate(&copy.Proof)
			if err := ValidateJournal(copy.Proof, d); err == nil {
				t.Fatal("modified journal proof accepted")
			}
		})
	}
	duplicate := vector.Proof
	duplicate.Entries = append(duplicate.Entries, duplicate.Entries[0])
	duplicate.Checksum = JournalChecksum(duplicate)
	if err = ValidateJournal(duplicate, d); err == nil {
		t.Fatal("duplicate input in complete journal accepted")
	}
	badSeq := vector.Proof
	badSeq.Entries = append([]Receipt(nil), badSeq.Entries...)
	badSeq.Entries[0].Seq = "10"
	badSeq.Checksum = JournalChecksum(badSeq)
	if err = ValidateJournal(badSeq, d); err == nil {
		t.Fatal("receipt from future sequence accepted")
	}
}
