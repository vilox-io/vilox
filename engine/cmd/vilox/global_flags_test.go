package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestGlobalFlagsCanSurroundCommandWithoutConsumingOwnedValues(t *testing.T) {
	for _, test := range []struct{ args, global, command []string }{
		{strings.Fields("--workspace one test --state root case.vilox.ts --timeout 2s --device device"), strings.Fields("--workspace one --state root --timeout 2s"), strings.Fields("test case.vilox.ts --device device")},
		{strings.Fields("engine stop --state root --wait --drain"), strings.Fields("--state root"), strings.Fields("engine stop --wait --drain")},
		{strings.Fields("exec --cwd work --workspace one node --state child"), strings.Fields("--workspace one"), strings.Fields("exec --cwd work node --state child")},
		{strings.Fields("device alias --alias --workspace --state root"), strings.Fields("--state root"), strings.Fields("device alias --alias --workspace")},
		{strings.Fields("--workspace=one test --json --timeout=0"), strings.Fields("--workspace=one --json --timeout=0"), strings.Fields("test")},
		{strings.Fields("custom -- --state child"), nil, strings.Fields("custom -- --state child")},
	} {
		global, command := globalFlags(test.args)
		if !reflect.DeepEqual(global, test.global) || !reflect.DeepEqual(command, test.command) {
			t.Fatal(test.args, global, command)
		}
	}
}
