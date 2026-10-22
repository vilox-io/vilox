package netplane

import (
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"testing"
)

func jsonOperations(t *testing.T, source string) []contracts.JSONPatchOperation {
	t.Helper()
	var operations []contracts.JSONPatchOperation
	if err := contracts.DecodeJSON([]byte(source), &operations); err != nil {
		t.Fatal(err)
	}
	return operations
}
func patchJSONForTest(t *testing.T, source, operations string) ([]byte, error) {
	t.Helper()
	scope := &rewriteScope{pool: nMemoryForTest(), workspace: "w"}
	defer scope.close()
	return patchJSON(scope, Rule{Action: "jsonPatch", JsonPatches: jsonOperations(t, operations)}, []byte(source))
}
func TestJSONPatchSixOperationsPreserveExactNumbersAndArraySemantics(t *testing.T) {
	result, err := patchJSONForTest(t, `{"id":1,"arr":["a","b"],"gone":null,"obj":{"x":true}}`, `[
 {"op":"test","path":"/id","value":1.0},
 {"op":"replace","path":"/id","value":9007199254740993},
 {"op":"add","path":"/arr/1","value":"insert"},
 {"op":"copy","from":"/obj","path":"/copied"},
 {"op":"move","from":"/arr/0","path":"/arr/-"},
 {"op":"remove","path":"/gone"}]`)
	if err != nil {
		t.Fatal(err)
	}
	value, err := strictJSON(result)
	if err != nil {
		t.Fatal(err)
	}
	object := value.(map[string]any)
	if object["id"].(json.Number).String() != "9007199254740993" {
		t.Fatal("integer was rounded", string(result))
	}
	array := object["arr"].([]any)
	if len(array) != 3 || array[0] != "insert" || array[1] != "b" || array[2] != "a" {
		t.Fatal(array)
	}
	if _, exists := object["gone"]; exists {
		t.Fatal("remove did not remove member")
	}
	if object["copied"].(map[string]any)["x"] != true {
		t.Fatal(object)
	}
}
func TestJSONPatchStrictPointerMissingNullAndNumericalEquality(t *testing.T) {
	for _, operations := range []string{
		`[{"op":"test","path":"/missing","value":null}]`,
		`[{"op":"replace","path":"/missing","value":0}]`,
		`[{"op":"add","path":"/missing/child","value":0}]`,
		`[{"op":"remove","path":"/arr/-1"}]`,
		`[{"op":"replace","path":"/arr/01","value":0}]`,
		`[{"op":"move","from":"/obj","path":"/obj/child"}]`,
		`[{"op":"test","path":"/id","value":9007199254740992}]`,
	} {
		if _, err := patchJSONForTest(t, `{"id":9007199254740993,"arr":[0,1],"obj":{}}`, operations); err == nil {
			t.Fatal("invalid operation succeeded", operations)
		}
	}
	result, err := patchJSONForTest(t, `{"id":1,"a/b":{"~key":false},"01":"old"}`, `[{"op":"test","path":"/id","value":1e0},{"op":"replace","path":"/a~1b/~0key","value":true},{"op":"replace","path":"/01","value":"new"}]`)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := strictJSON(result)
	if value.(map[string]any)["01"] != "new" {
		t.Fatal(string(result))
	}
}
func TestJSONPatchRootScalarCopyMoveAndRemovedDocument(t *testing.T) {
	result, err := patchJSONForTest(t, `3`, `[{"op":"test","path":"","value":3.00},{"op":"replace","path":"","value":{"id":9007199254740993}},{"op":"copy","from":"","path":"/backup"},{"op":"move","from":"/backup/id","path":""}]`)
	if err != nil || string(result) != "9007199254740993" {
		t.Fatal(string(result), err)
	}
	result, err = patchJSONForTest(t, `{"old":true}`, `[{"op":"remove","path":""},{"op":"add","path":"","value":null}]`)
	if err != nil || string(result) != "null" {
		t.Fatal(string(result), err)
	}
	result, err = patchJSONForTest(t, `{"old":true}`, `[{"op":"remove","path":""}]`)
	if err != nil || len(result) != 0 {
		t.Fatal(string(result), err)
	}
	result, err = patchJSONForTest(t, `[0,{"notB":true},{"b":{}}]`, `[{"op":"move","from":"/0","path":"/1/b/x"}]`)
	if err != nil {
		t.Fatal(err)
	}
	value, _ := strictJSON(result)
	if value.([]any)[1].(map[string]any)["b"].(map[string]any)["x"].(json.Number).String() != "0" {
		t.Fatal(string(result))
	}
}
func TestJSONPatchRejectsAmbiguousDocumentAndMalformedRule(t *testing.T) {
	if _, err := patchJSONForTest(t, `{"duplicate":1,"duplicate":2}`, `[{"op":"replace","path":"/duplicate","value":3}]`); err == nil {
		t.Fatal("ambiguous object silently selected a member")
	}
	for _, operations := range []string{`[{"op":"copy","path":"/a"}]`, `[{"op":"replace","path":"/a"}]`, `[{"op":"add","path":"/bad~2","value":1}]`, `[{"op":"add","path":"/a","value":{"duplicate":1,"duplicate":2}}]`} {
		if err := validateJSONPatchRule(Rule{Action: "jsonPatch", JsonPatches: jsonOperations(t, operations)}); err == nil {
			t.Fatal("invalid canonical rule accepted", operations)
		}
	}
}
