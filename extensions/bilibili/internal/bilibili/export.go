package bilibili

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"net/url"
	"sort"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"dev.vilox/engine/internal/contracts"
)

type ExportFile struct {
	Path string `json:"path"`
	Body []byte `json:"bodyBase64"`
}
type CommandExport struct {
	Command string       `json:"command"`
	Files   []ExportFile `json:"files"`
}
type ExportInput struct {
	Flow       contracts.Flow `json:"flow"`
	Body       []byte         `json:"bodyBase64"`
	Descriptor []byte         `json:"descriptorBase64,omitempty"`
}

func quote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
func (p *Protocol) ExportCommand(kind string, input ExportInput) (CommandExport, error) {
	result := CommandExport{Files: []ExportFile{}}
	target, err := url.Parse(input.Flow.URL)
	if err != nil || target.User != nil || target.Hostname() == "" || target.Scheme != "https" && target.Scheme != "http" {
		return result, errors.New("BILIBILI_EXPORT_URL_INVALID")
	}
	args := []string{}
	switch kind {
	case "curl":
		args = []string{"curl", "--globoff", "--path-as-is", "--request", quote(input.Flow.Method), "--url", quote(input.Flow.URL)}
	case "grpcurl":
		if len(input.Descriptor) == 0 {
			return result, errors.New("BILIBILI_EXPORT_DESCRIPTOR_REQUIRED")
		}
		if _, err := ImportDescriptor(input.Descriptor, "export"); err != nil {
			return result, err
		}
		schemas, err := netplane.DescriptorSet(input.Descriptor)
		if err != nil {
			return result, err
		}
		p, err = NewProtocol(schemas.Files)
		if err != nil {
			return result, err
		}
		if input.Flow.Method != "POST" {
			return result, errors.New("BILIBILI_EXPORT_GRPC_POST_REQUIRED")
		}
		args = []string{"grpcurl"}
		if target.Scheme == "http" {
			args = append(args, "-plaintext")
		}
		args = append(args, "-protoset", quote("request.desc"))
		result.Files = append(result.Files, ExportFile{Path: "request.desc", Body: input.Descriptor})
	default:
		return result, errors.New("BILIBILI_EXPORT_KIND_INVALID")
	}
	present := map[string]bool{}
	names := make([]string, 0, len(input.Flow.RequestHeaders))
	for name := range input.Flow.RequestHeaders {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		lower := strings.ToLower(name)
		present[lower] = true
		switch lower {
		case "host", "content-length", "transfer-encoding", "connection", "te":
			continue
		}
		if strings.HasPrefix(name, ":") || kind == "grpcurl" && (lower == "content-type" || lower == "grpc-encoding" || lower == "grpc-accept-encoding") {
			continue
		}
		header := name + ": " + input.Flow.RequestHeaders[name]
		// curl's semicolon form preserves an explicitly empty header;
		// "Name:" instead removes it. https://curl.se/docs/manpage.html#-H
		if kind == "curl" && input.Flow.RequestHeaders[name] == "" {
			header = name + ";"
		}
		args = append(args, "-H", quote(header))
	}
	if kind == "curl" {
		for _, name := range []string{"Accept", "User-Agent", "Content-Type", "Expect"} {
			if !present[strings.ToLower(name)] {
				args = append(args, "-H", quote(name+":"))
			}
		}
		if len(input.Body) > 0 {
			result.Files = append(result.Files, ExportFile{Path: "request.body", Body: input.Body})
			args = append(args, "--data-binary", "@"+quote("request.body"))
		}
	} else {
		messageType, err := p.MethodMessage(target.RequestURI(), "request")
		if err != nil {
			return result, err
		}
		// Export exactly one message. Streaming captures require a streaming client.
		frames, err := decodeExportGRPC(input.Body, input.Flow.RequestHeaders)
		if err != nil {
			return result, err
		}
		message, err := p.Decode(messageType, frames)
		if err != nil {
			return result, err
		}
		name, err := MethodName(target.RequestURI())
		if err != nil {
			return result, err
		}
		method := string(name)
		index := strings.LastIndex(method, ".")
		method = method[:index] + "/" + method[index+1:]
		host := target.Host
		if target.Port() == "" {
			port := "443"
			if target.Scheme == "http" {
				port = "80"
			}
			host = net.JoinHostPort(target.Hostname(), port)
		}
		result.Files = append(result.Files, ExportFile{Path: "request.json", Body: message})
		args = append(args, "-d", "@", quote(host), quote(method), "<", quote("request.json"))
	}
	result.Command = strings.Join(args, " ")
	return result, nil
}

// AVIFPreview delegates actual decoding to the browser's AVIF decoder. The
// generated standalone document embeds only the original image bytes.
func AVIFPreview(body []byte) (CommandExport, error) {
	if len(body) < 16 || string(body[4:8]) != "ftyp" {
		return CommandExport{}, errors.New("BILIBILI_AVIF_CONTAINER_INVALID")
	}
	size := uint64(binary.BigEndian.Uint32(body[:4]))
	if size < 16 || size > uint64(len(body)) {
		return CommandExport{}, errors.New("BILIBILI_AVIF_CONTAINER_INVALID")
	}
	avif := string(body[8:12]) == "avif" || string(body[8:12]) == "avis"
	for i := 16; uint64(i+4) <= size; i += 4 {
		if string(body[i:i+4]) == "avif" || string(body[i:i+4]) == "avis" {
			avif = true
			break
		}
	}
	if !avif {
		return CommandExport{}, errors.New("BILIBILI_AVIF_BRAND_REQUIRED")
	}
	document := []byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>AVIF evidence preview</title><style>body{margin:0;background:#202124;color:#fff;font:14px system-ui}img{display:block;max-width:100%;max-height:100vh;margin:auto}output{display:block;padding:12px}</style><img alt="Captured AVIF" src="data:image/avif;base64,` + base64.StdEncoding.EncodeToString(body) + `" onerror="document.querySelector('output').textContent='AVIF decoding failed in this browser'"><output></output>`)
	return CommandExport{Files: []ExportFile{{Path: "preview.html", Body: document}}}, nil
}

func decodeExportGRPC(body []byte, headers map[string]string) ([]byte, error) {
	encoding := ""
	for name, value := range headers {
		if strings.EqualFold(name, "grpc-encoding") {
			encoding = value
		}
	}
	return netplane.DecodeUnary(body, encoding)
}
