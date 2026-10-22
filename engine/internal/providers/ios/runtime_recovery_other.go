//go:build !darwin || !cgo

package ios

import "dev.vilox/engine/internal/providers"

type runtimeProcess = providers.RuntimeProcessIdentity

var readRuntimeProcess = providers.ReadRuntimeProcess
var readHostRuntimeBoot = providers.ReadHostRuntimeBoot
