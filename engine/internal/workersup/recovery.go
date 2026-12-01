package workersup

import (
	"dev.vilox/engine/internal/contracts"
)

func workerClosureRetired(closure contracts.ResourceClosure) bool {
	return closure.Status == "closed" || closure.Status == "superseded"
}
