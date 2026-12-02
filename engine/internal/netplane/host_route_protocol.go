package netplane

// Application offsets start after this connection's completed downstream TLS
// handshake. They never describe original TCP offsets or encrypted TLS bytes.
type opaqueTLSLayer struct {
	HandshakeComplete  bool   `json:"handshakeComplete"`
	Version            uint16 `json:"version"`
	CipherSuite        uint16 `json:"cipherSuite"`
	ServerName         string `json:"serverName"`
	NegotiatedProtocol string `json:"negotiatedProtocol"`
}
