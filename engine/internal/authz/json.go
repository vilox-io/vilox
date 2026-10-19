package authz

import "encoding/json"

func decode(b []byte, out any) error { return json.Unmarshal(b, out) }
