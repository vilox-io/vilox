// Command lab-server is the deterministic backend for Vilox Lab.
//
// Each listener serves HTTP/1.1 and HTTP/2. Fixture TLS obtains its short-lived
// leaf from the same private Engine CA used by capture.
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
)

func main() {
	var addresses, fixtureAddresses []string
	flag.Func("addr", "listen address; repeat for loopback/LAN (default :8787)", func(value string) error {
		addresses = append(addresses, value)
		return nil
	})
	cert := flag.String("tls-cert", "", "PEM certificate trusted by each prepared client")
	key := flag.String("tls-key", "", "matching PEM private key")
	flag.Func("fixture-tls-addr", "explicit additional TLS IP:port; repeat for loopback/LAN", func(value string) error {
		fixtureAddresses = append(fixtureAddresses, value)
		return nil
	})
	fixtureDirectory := flag.String("fixture-tls-directory", "", "new private material directory; existing paths are never overwritten")
	engineOperatorSocket := flag.String("engine-operator-socket", "", "same-user Engine operator socket used to issue fixture TLS")
	lanInterface := flag.String("lan-interface", "", "automatic fixture LAN interface (default current primary interface)")
	httpPort := flag.String("http-port", "8787", "HTTP port for automatic fixture listeners")
	tlsPort := flag.String("https-port", "9443", "TLS port for automatic fixture listeners")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if *fixtureDirectory != "" && len(addresses) == 0 && len(fixtureAddresses) == 0 && len(fixtureIPs) == 0 && *cert == "" && *key == "" {
		lab.followPrimary = *lanInterface == ""
		lab.lanInterface, addresses, fixtureAddresses, fixtureIPs, err = automaticFixtureAddresses(ctx, *lanInterface, *httpPort, *tlsPort)
		if err != nil {
			log.Fatal(err)
		}
	} else if *lanInterface != "" {
		log.Fatal("lan-interface selects automatic fixture listeners; do not mix explicit addresses or certificate IPs")
	}
	if len(addresses) == 0 {
		addresses = []string{":8787"}
	}
	if len(fixtureAddresses) > 0 || *fixtureDirectory != "" || len(fixtureIPs) > 0 {
		if len(fixtureAddresses) == 0 || *fixtureDirectory == "" || len(fixtureIPs) == 0 || *cert != "" || *key != "" || *engineOperatorSocket == "" {
			log.Fatal("fixture TLS requires addr, new directory, IPs and --engine-operator-socket; do not mix external tls-cert/key")
		}
		err = serveFixture(ctx, lab, addresses, fixtureAddresses, *fixtureDirectory, fixtureIPs, *engineOperatorSocket)
	} else {
		if *engineOperatorSocket != "" {
			log.Fatal("engine-operator-socket is only valid with fixture TLS")
		}
		err = serveOrdinary(ctx, lab, addresses, *cert, *key)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func serveOrdinary(ctx context.Context, lab *Lab, addresses []string, cert, key string) (err error) {
	plan, err := parseListenAddresses(addresses)
	if err != nil {
		return err
	}
	listeners, _, err := plan.open(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeListeners(listeners)) }()
	var certificate *tls.Certificate
	plain, secure := listeners, []*ownedListener(nil)
	if cert != "" {
		var pair tls.Certificate
		pair, err = tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return err
		}
		certificate, plain, secure = &pair, nil, listeners
	}
	return serveListeners(ctx, lab, plain, secure, certificate, nil, nil, func() error {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"instance": lab.instance})
	})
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
