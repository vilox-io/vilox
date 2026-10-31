// Command lab-server is the deterministic backend for Vilox Lab.
//
// One port serves HTTP/1.1 and HTTP/2 cleartext (prior knowledge), which is
// what the gRPC and HTTP/2 Lab screens use. See ../spec.yaml for the contract.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("addr", ":8787", "listen address")
	flag.Parse()
	srv := newServer(*addr, NewLab())
	log.Printf("vilox lab server listening on %s", *addr)
	log.Fatal(srv.ListenAndServe())
}

func newServer(addr string, lab *Lab) *http.Server {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Addr:              addr,
		Handler:           lab,
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
	}
}
