// mtest-codec is a transport-independent, bounded JSON-lines protobuf worker.
package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	network "mtest.local/network"
	"os"
)

type request struct {
	Version    int               `json:"version"`
	ID         string            `json:"id"`
	Operation  string            `json:"operation"`
	SchemaHash string            `json:"schemaHash,omitempty"`
	Method     string            `json:"method,omitempty"`
	Body       string            `json:"body,omitempty"`
	JSON       json.RawMessage   `json:"json,omitempty"`
	Encoding   string            `json:"encoding,omitempty"`
	Request    bool              `json:"request,omitempty"`
	Patches    []network.PBPatch `json:"patches,omitempty"`
}
type response struct {
	Version    int             `json:"version"`
	ID         string          `json:"id"`
	OK         bool            `json:"ok"`
	SchemaHash string          `json:"schemaHash,omitempty"`
	Body       []byte          `json:"body,omitempty"`
	JSON       json.RawMessage `json:"json,omitempty"`
	Error      string          `json:"error,omitempty"`
}

func execute(r request, registry *network.Registry) (response, error) {
	out := response{Version: 1, ID: r.ID}
	if r.Version != 1 || len(r.ID) == 0 || len(r.ID) > 160 {
		return out, fmt.Errorf("unsupported codec request")
	}
	if registry != nil {
		out.SchemaHash = registry.Hash
	}
	if r.Operation == "health" {
		out.OK = true
		return out, nil
	}
	wire, err := base64.StdEncoding.Strict().DecodeString(r.Body)
	if err != nil || len(wire) > network.MaxMessage+5 {
		return out, fmt.Errorf("invalid or oversized body")
	}
	if r.Operation == "json.patch" {
		out.Body, err = network.PatchJSON(wire, r.Patches)
	} else {
		if registry == nil || r.SchemaHash != registry.Hash {
			return out, fmt.Errorf("schema hash mismatch or unavailable schema")
		}
		switch r.Operation {
		case "decode":
			out.JSON, err = registry.Decode(r.Method, wire, r.Encoding, r.Request)
		case "encode":
			out.Body, err = registry.Encode(r.Method, r.JSON, r.Request)
		case "patch.unary":
			if r.Request {
				return out, fmt.Errorf("request patching is not supported")
			}
			out.Body, err = registry.PatchUnary(r.Method, wire, r.Encoding, r.Patches)
		default:
			return out, fmt.Errorf("unsupported codec operation")
		}
	}
	out.OK = err == nil
	return out, err
}
func serve(in io.Reader, out io.Writer, registry *network.Registry) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 24<<20)
	encoder := json.NewEncoder(out)
	for scanner.Scan() {
		var req request
		decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		decoder.DisallowUnknownFields()
		err := decoder.Decode(&req)
		if err == nil {
			var extra any
			if decoder.Decode(&extra) != io.EOF {
				err = fmt.Errorf("trailing request data")
			}
		}
		res := response{Version: 1, ID: req.ID}
		if err == nil {
			res, err = execute(req, registry)
		}
		if err != nil {
			res.OK = false
			res.Error = err.Error()
			res.Body = nil
			res.JSON = nil
		}
		if err = encoder.Encode(res); err != nil {
			return err
		}
	}
	return scanner.Err()
}
func main() {
	schema := flag.String("schema", "", "immutable local descriptor or proto source")
	flag.Parse()
	var registry *network.Registry
	var err error
	if *schema != "" {
		registry, err = network.LoadSchema(*schema)
	}
	if err == nil {
		err = serve(os.Stdin, os.Stdout, registry)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
