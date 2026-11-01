package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScreenPreservesActionOriginAndEvidenceWhileMarkingNodes(t *testing.T) {
	raw := json.RawMessage(`{"obsId":"obs","origin":{"holdId":"hold","connectionHash":"owner"},"sessionId":"native","inputStateHash":"state","screenshotRef":"shot","treeRef":"tree","treeStructure":"raw private representation","tree":[{"nodeId":"n1","text":"Buy","id":"buy","enabled":true,"clickable":true,"bounds":[0,0,10,10]}]}`)
	output, err := Screen(raw)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if json.Unmarshal(output, &result) != nil {
		t.Fatal(string(output))
	}
	if result["obsId"] != "obs" || result["treeRef"] != "tree" || result["inputStateHash"] != "state" || !strings.Contains(result["markedTree"].(string), "[n1]") || result["tree"] != nil || result["treeStructure"] != nil {
		t.Fatal(result)
	}
}
