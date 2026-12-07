// Command lab-server is the deterministic backend for Vilox Lab.
//
// Each listener serves HTTP/1.1 and HTTP/2.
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
	var addresses []string
	flag.Func("addr", "standalone listen address; repeat to bind multiple addresses (default 127.0.0.1:8787)", func(value string) error {
		addresses = append(addresses, value)
		return nil
	})
	cert := flag.String("tls-cert", "", "PEM certificate trusted by each prepared client")
	key := flag.String("tls-key", "", "matching PEM private key")
	fixtureDirectory := flag.String("fixture-tls-directory", "", "private directory for the loopback fixture's persistent CA")
	httpPort := flag.String("http-port", "8787", "loopback fixture control port")
	tlsPort := flag.String("https-port", "9443", "loopback fixture HTTPS port")
	flag.Parse()
	if (*cert == "") != (*key == "") {
		log.Fatal("tls-cert and tls-key must be supplied together")
	}
	lab := NewLab()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if *fixtureDirectory != "" {
		if len(addresses) != 0 || *cert != "" {
			log.Fatal("fixture TLS cannot be combined with standalone addr or tls-cert/key")
		}
		err = serveFixture(ctx, lab, *fixtureDirectory, *httpPort, *tlsPort)
	} else {
		if len(addresses) == 0 {
			addresses = []string{"127.0.0.1:8787"}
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
