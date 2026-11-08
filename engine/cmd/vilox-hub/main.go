package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"dev.vilox/engine/internal/hub"
	"golang.org/x/sys/unix"
)

// Packaging supplies the existing product version and frozen source identity.
// Direct developer builds remain explicitly unversioned.
var buildVersion = "unversioned"
var buildSourceHash = "unversioned"
var buildSchemaHash = "unversioned"
var buildID = "unversioned"

func privateFile(path string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("an absolute private configuration/token file is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("configuration/token file must be a regular file with mode 0600")
	}
	return os.ReadFile(path)
}
func configFile(path string, out any) error {
	b, err := privateFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if err = d.Decode(out); err != nil {
		return err
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("configuration must contain exactly one JSON document")
	}
	return nil
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: vilox-hub version|serve|agent|notify|rpc|asset [explicit configuration]")
	}
	if args[0] == "version" {
		if len(args) != 1 {
			return fmt.Errorf("version accepts no configuration or arguments")
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"component": "vilox-hub", "version": buildVersion, "sourceTreeSha256": buildSourceHash, "schemaHash": buildSchemaHash, "buildId": buildID, "protocolVersion": hub.Protocol, "goos": runtime.GOOS, "goarch": runtime.GOARCH})
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	configPath := f.String("config", "", "absolute private configuration path")
	switch args[0] {
	case "asset":
		return assetCommand(ctx, args[1:])
	case "notify":
		once := f.Bool("once", false, "consume one pass of authorized project notifications")
		status := f.Bool("status", false, "print retained notification delivery/ACK records without sending")
		retryUnknown := f.Bool("retry-unknown", false, "explicitly authorize one resend of ambiguous deliveries, retaining their delivery IDs")
		state := f.String("state-root", "", "absolute private notification consumer directory; retain across restarts")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 || *retryUnknown && (!*once || *status) || *once && *status {
			return fmt.Errorf("notify accepts no positional arguments; retry-unknown requires once; status cannot send")
		}
		var cfg hub.NotificationConfig
		if err := configFile(*configPath, &cfg); err != nil {
			return err
		}
		token, err := privateFile(cfg.TokenFile)
		if err != nil {
			return err
		}
		client, err := hub.NewClient(cfg.HubURL, strings.TrimSpace(string(token)), cfg.Schema)
		if err != nil {
			return err
		}
		for i := range cfg.Targets {
			if cfg.Targets[i].TokenFile == "" {
				continue
			}
			secret, readErr := privateFile(cfg.Targets[i].TokenFile)
			if readErr != nil {
				return readErr
			}
			cfg.Targets[i].BearerToken = strings.TrimSpace(string(secret))
			if cfg.Targets[i].BearerToken == "" || strings.ContainsAny(cfg.Targets[i].BearerToken, "\r\n") {
				return fmt.Errorf("notification target token must be nonempty and contain no line breaks")
			}
		}
		notifier, err := hub.OpenNotifier(cfg, client, *state)
		if err != nil {
			return err
		}
		defer notifier.Close()
		if *status {
			return notifier.Status(os.Stdout)
		}
		for {
			result, tickErr := notifier.Tick(ctx, *retryUnknown)
			if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
				return err
			}
			if tickErr != nil {
				return tickErr
			}
			if *once {
				if result.Failed > 0 || result.Unknown > 0 {
					return fmt.Errorf("notification delivery is incomplete; inspect notify --status before any ambiguous resend")
				}
				return nil
			}
			timer := time.NewTimer(time.Duration(cfg.PollSeconds) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
	case "serve":
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		var cfg hub.Config
		if err := configFile(*configPath, &cfg); err != nil {
			return err
		}
		if cfg.Listen == "" {
			return fmt.Errorf("listen is required; no default public listener")
		}
		if !hub.IsLoopback(cfg.Listen) && (cfg.TLSCert == "" || cfg.TLSKey == "") {
			return fmt.Errorf("a non-loopback Hub requires an explicit TLS certificate and key")
		}
		if (cfg.TLSCert == "") != (cfg.TLSKey == "") {
			return fmt.Errorf("TLS certificate and key must be supplied together")
		}
		h, err := hub.Open(cfg)
		if err != nil {
			return err
		}
		defer h.Close()
		listener, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return err
		}
		server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
		fmt.Fprintln(os.Stdout, string(mustJSON(map[string]any{"protocol": hub.Protocol, "address": listener.Addr().String(), "tls": cfg.TLSCert != ""})))
		done := make(chan error, 1)
		go func() {
			if cfg.TLSCert != "" {
				done <- server.ServeTLS(listener, cfg.TLSCert, cfg.TLSKey)
			} else {
				done <- server.Serve(listener)
			}
		}()
		select {
		case err = <-done:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ctx.Done():
			stop, end := context.WithTimeout(context.Background(), 10*time.Second)
			defer end()
			return server.Shutdown(stop)
		}
	case "agent":
		once := f.Bool("once", false, "perform one reconciliation/scheduling tick, leaving active work owned")
		state := f.String("state-root", "", "absolute private agent ownership directory")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		var cfg hub.AgentConfig
		if err := configFile(*configPath, &cfg); err != nil {
			return err
		}
		if cfg.PollSeconds < 1 || !filepath.IsAbs(*state) {
			return fmt.Errorf("positive pollSeconds and explicit absolute --state-root are required")
		}
		if err := cfg.ValidateDeviceIDs(); err != nil {
			return err
		}
		if err := os.MkdirAll(*state, 0700); err != nil {
			return err
		}
		lock, err := os.OpenFile(filepath.Join(*state, "agent.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			return fmt.Errorf("this local Hub agent producer is already running: %w", err)
		}
		token, err := privateFile(cfg.TokenFile)
		if err != nil {
			return err
		}
		client, err := hub.NewClient(cfg.HubURL, strings.TrimSpace(string(token)), cfg.Schema)
		if err != nil {
			return err
		}
		engine, err := hub.NewEngineClient(cfg.EngineSocket)
		if err != nil {
			return err
		}
		a := &hub.Agent{Hub: client, Engine: engine, Config: cfg, StateRoot: *state}
		for {
			err = a.Tick(ctx)
			if len(a.Diagnostics) > 0 {
				if outputErr := json.NewEncoder(os.Stderr).Encode(map[string]any{"component": "vilox-hub-agent", "archiveDiagnostics": a.Diagnostics}); outputErr != nil {
					return outputErr
				}
			}
			if err != nil {
				return err
			}
			if *once {
				return nil
			}
			timer := time.NewTimer(time.Duration(cfg.PollSeconds) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
	case "rpc":
		address := f.String("url", "", "explicit Hub HTTPS or loopback HTTP origin")
		tokenFile := f.String("token-file", "", "absolute private token file")
		schema := f.String("schema", "", "authoritative Hub schema path")
		team := f.String("team", "", "team id")
		project := f.String("project", "", "project id")
		method := f.String("method", "", "Hub method")
		request := f.String("request-id", "", "original request id; retain it on an unknown response")
		params := f.String("params", "{}", "canonical JSON params")
		paramsFile := f.String("params-file", "", "absolute private JSON params file, for credential-bearing requests")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if *paramsFile != "" {
			if *params != "{}" {
				return fmt.Errorf("choose params or params-file")
			}
			b, err := privateFile(*paramsFile)
			if err != nil {
				return err
			}
			*params = string(b)
		}
		token, err := privateFile(*tokenFile)
		if err != nil {
			return err
		}
		client, err := hub.NewClient(*address, strings.TrimSpace(string(token)), *schema)
		if err != nil {
			return err
		}
		var result json.RawMessage
		err = client.Call(ctx, hub.Request{Protocol: hub.Protocol, RequestID: *request, Method: *method, TeamID: *team, ProjectID: *project, Params: json.RawMessage(*params)}, &result)
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, string(result))
		return nil
	}
	return fmt.Errorf("unknown Hub command")
}
func mustJSON(value any) []byte {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return b
}
