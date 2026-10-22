package providers

import (
	"context"
	"errors"
	"testing"
)

func TestChangedBootClosureRequiresStableHardwareBootAndAbsentProcess(t *testing.T) {
	const old = "694229a4-f7cb-4da6-a088-ec698982d232"
	const next = "654b2e40-d280-4cca-834e-bb9e10fef003"
	for _, mode := range []string{"rebooted", "same-boot", "unknown-hardware", "missing-old-boot", "process-present", "truncated-inventory", "invalid-pid", "reboot-during-read"} {
		t.Run(mode, func(t *testing.T) {
			previous := old
			if mode == "missing-old-boot" {
				previous = ""
			}
			reads, inventories := 0, 0
			proof, changed, err := VerifyProcessClosedAfterBoot(context.Background(), previous, func(context.Context) (string, error) {
				reads++
				if mode == "unknown-hardware" {
					return "", errors.New("wrong hardware")
				}
				if mode == "same-boot" || mode == "reboot-during-read" && reads == 2 {
					return old, nil
				}
				return next, nil
			}, func(context.Context) ([]byte, error) {
				inventories++
				switch mode {
				case "process-present":
					return []byte("PID NAME\n12 dev.vilox.mobile:instrumentation\n"), nil
				case "truncated-inventory":
					return []byte("PID NAME\n12 adbd"), nil
				case "invalid-pid":
					return []byte("PID NAME\n0 adbd\n"), nil
				default:
					return []byte("PID NAME\n12 adbd\n"), nil
				}
			})
			if mode == "same-boot" {
				if err != nil || changed || proof != "" || inventories != 0 {
					t.Fatal("same boot claimed process closure", proof, changed, err)
				}
			} else if mode == "rebooted" {
				if err != nil || !changed || proof != "old-process-absent-after-boot:"+old+":"+next || reads != 2 {
					t.Fatal(proof, changed, err)
				}
			} else if err == nil || proof != "" {
				t.Fatal("unverified closure accepted", proof, changed, err)
			}
		})
	}
}
