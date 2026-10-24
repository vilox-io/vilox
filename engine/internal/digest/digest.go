package digest

import (
	"crypto/sha256"
	"encoding/hex"
)

func Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
