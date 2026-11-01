// Command lab-server is the deterministic backend for Vilox Lab.
//
// One listener serves HTTP/1.1 and HTTP/2. Supply an explicitly trusted TLS
// certificate/key for URLSession clients, or use cleartext prior knowledge.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("addr", ":8787", "listen address")
	cert := flag.String("tls-cert", "", "PEM certificate trusted by each prepared client")
	key := flag.String("tls-key", "", "matching PEM private key")
	flag.Parse()
	if (*cert == "") != (*key == "") {
		log.Fatal("tls-cert and tls-key must be supplied together")
	}
	lab := NewLab()
	srv := newServer(*addr, lab)
	fmt.Printf("{\"instance\":%q}\n", lab.instance)
	log.Printf("vilox lab server listening on %s", *addr)
	if *cert != "" {
		log.Fatal(srv.ListenAndServeTLS(*cert, *key))
	}
	log.Fatal(srv.ListenAndServe())
}

func newServer(addr string, lab *Lab) *http.Server {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{
		Addr:              addr,
		Handler:           lab,
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
