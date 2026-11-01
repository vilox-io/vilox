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

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

func main() {
	addr := flag.String("addr", ":8787", "listen address")
	cert := flag.String("tls-cert", "", "PEM certificate trusted by each prepared client")
	key := flag.String("tls-key", "", "matching PEM private key")
	fixtureAddr := flag.String("fixture-tls-addr", "", "explicit additional TLS listener; owns a fresh per-process fixture CA")
	fixtureDirectory := flag.String("fixture-tls-directory", "", "new private material directory; existing paths are never overwritten")
	var fixtureIPs []string
	flag.Func("fixture-tls-ip", "explicit certificate IP and advertised origin; repeat for loopback/LAN", func(value string) error {
		fixtureIPs = append(fixtureIPs, value)
		return nil
	})
	flag.Parse()
	if (*cert == "") != (*key == "") {
		log.Fatal("tls-cert and tls-key must be supplied together")
	}
	lab := NewLab()
	if *fixtureAddr != "" || *fixtureDirectory != "" || len(fixtureIPs) > 0 {
		if *fixtureAddr == "" || *fixtureDirectory == "" || len(fixtureIPs) == 0 || *cert != "" || *key != "" {
			log.Fatal("fixture TLS requires addr, new directory and IPs; do not mix external tls-cert/key")
		}
		log.Fatal(serveFixture(lab, *addr, *fixtureAddr, *fixtureDirectory, fixtureIPs))
	}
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
		Addr: addr,
		// net/http handles prior knowledge; Harmony's system HTTP client uses
		// HTTP/1.1 Upgrade instead. Both must reach the same real HTTP/2 handler.
		Handler:           h2c.NewHandler(lab, &http2.Server{}),
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
