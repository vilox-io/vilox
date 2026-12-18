package agentloop

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

type webNode struct {
	FrameURL        string `json:"frameUrl,omitempty"`
	ShadowHost      bool   `json:"shadowHost,omitempty"`
	Empty           *bool  `json:"empty,omitempty"`
	MatchesLastFill *bool  `json:"matchesLastFill,omitempty"`
	Protected       bool   `json:"protected,omitempty"`
	Ref             int    `json:"ref"`
	ID              string `json:"id,omitempty"`
	Tag             string `json:"tag,omitempty"`
	Text            string `json:"text,omitempty"`
	Visible         bool   `json:"visible"`
	Enabled         bool   `json:"enabled"`
	Editable        bool   `json:"editable,omitempty"`
	Checked         *bool  `json:"checked,omitempty"`
	Focused         bool   `json:"focused,omitempty"`
	// TextTruncated reports that either the DOM snapshot or the model view
	// shortened the text, so the exact text selector cannot use it.
	TextTruncated bool `json:"textTruncated,omitempty"`
}

type webScreen struct {
	Title         string               `json:"title,omitempty"`
	ObservationID string               `json:"observationId"`
	Binding       contracts.WebBinding `json:"binding"`
	Nodes         []webNode            `json:"nodes"`
	Truncated     bool                 `json:"truncated,omitempty"`
}

// Persist field state for the final report without persisting form values.
func (s *webScreen) historyControls() []map[string]any {
	var controls []map[string]any
	for _, node := range s.Nodes {
		if node.Protected || (node.Enabled && node.Empty == nil) {
			continue
		}
		control := map[string]any{"id": node.ID, "ref": node.Ref, "enabled": node.Enabled}
		if node.Empty != nil {
			control["empty"] = *node.Empty
		}
		if node.MatchesLastFill != nil {
			control["matchesLastFill"] = *node.MatchesLastFill
		}
		controls = append(controls, control)
	}
	return controls
}

func compactWebScreen(id string, inspection contracts.WebInspection) *webScreen {
	screen := &webScreen{
		ObservationID: id,
		Binding:       inspection.Binding,
		Nodes:         make([]webNode, 0, len(inspection.Elements)),
		Truncated:     !inspection.Complete || inspection.Total != int64(len(inspection.Elements)),
	}
	for _, element := range inspection.Elements {
		if len(screen.Nodes) == 120 {
			screen.Truncated = true
			break
		}
		var empty *bool
		if element.Editable && !element.Protected && element.ValueAvailable && element.Value != nil {
			blank := *element.Value == ""
			empty = &blank
		}
		text := screenText(element.Text)
		if element.Editable || element.Protected {
			text = ""
		}
		shortened := len([]rune(strings.TrimSpace(element.Text))) > 120
		screen.Nodes = append(screen.Nodes, webNode{
			FrameURL: element.FrameURL, ShadowHost: element.ShadowHost, Empty: empty, Protected: element.Protected,
			Ref:           len(screen.Nodes) + 1,
			ID:            element.ID,
			Tag:           element.Tag,
			Text:          text,
			Visible:       element.Visible,
			Enabled:       element.Enabled,
			Editable:      element.Editable,
			Checked:       element.Checked,
			Focused:       element.Focused,
			TextTruncated: shortened || !element.TextComplete || sensitiveText(text),
		})
	}
	return screen
}

// Compare only the most recent fill in this turn. The model can verify
// exact readback without receiving existing or autofilled form values.
func (s *webScreen) compareLastFill(session *Session, capture contracts.WebInspection) {
	for i := len(session.Calls) - 1; i >= 0; i-- {
		call := session.Calls[i]
		if call.Turn != session.Turn || call.Method == "app.launch" || call.Method == "device.act" {
			return
		}
		if call.Method != "web.fill" || call.Status != "done" {
			continue
		}
		params := decode(call.Params)
		text, ok := params["text"].(string)
		if !ok || draftSensitive(params) {
			return
		}
		address := map[string]any{}
		setWebAddress(address, capture.Binding.URL)
		if stringValue(params["url"]) != redactURL(stringValue(address["url"])) {
			return
		}
		var selector contracts.WebSelector
		var roots []contracts.WebRoot
		if contracts.DecodeJSON(encode(params["selector"]), &selector) != nil ||
			contracts.DecodeJSON(encode(params["rootPath"]), &roots) != nil ||
			!slices.Equal(roots, capture.Binding.RootPath) {
			return
		}
		for index, node := range s.Nodes {
			if node.Empty == nil {
				continue
			}
			actual, err := s.selector(node.Ref)
			if err == nil && reflect.DeepEqual(actual, selector) {
				matched := *capture.Elements[index].Value == text
				s.Nodes[index].MatchesLastFill = &matched
				return
			}
		}
		return
	}
}

func (s *webScreen) selector(ref int) (contracts.WebSelector, error) {
	if s == nil || ref < 1 || ref > len(s.Nodes) {
		return contracts.WebSelector{}, errors.New("AGENT_NODE_NOT_OBSERVED")
	}
	node := s.Nodes[ref-1]
	if !s.Truncated {
		if node.ID != "" {
			matches := 0
			for _, candidate := range s.Nodes {
				if candidate.ID == node.ID {
					matches++
				}
			}
			if matches == 1 {
				value := "#" + escapeCSSIdentifier(node.ID)
				if len(value) <= 4096 {
					return contracts.WebSelector{Steps: []contracts.WebSelectorStep{{Kind: "css", Value: value}}}, nil
				}
			}
		}
		text := strings.TrimSpace(node.Text)
		if !node.TextTruncated && !sensitiveText(text) && text != "" {
			matches := 0
			for _, candidate := range s.Nodes {
				if !candidate.TextTruncated && strings.TrimSpace(candidate.Text) == text {
					matches++
				}
			}
			if matches == 1 && len(text) <= 4096 {
				return contracts.WebSelector{Steps: []contracts.WebSelectorStep{{
					Kind: "text", Value: text, Exact: true,
				}}}, nil
			}
		}
	}
	text := strings.TrimSpace(node.Text)
	if node.ID != "" || (!node.TextTruncated && !sensitiveText(text) && text != "") {
		return contracts.WebSelector{}, errors.New("AGENT_NODE_AMBIGUOUS")
	}
	return contracts.WebSelector{}, errors.New("AGENT_NODE_NEEDS_ANCHOR")
}

func escapeCSSIdentifier(value string) string {
	var escaped strings.Builder
	escaped.Grow(len(value))
	for index, char := range value {
		switch {
		case char == 0:
			escaped.WriteRune('\uFFFD')
		case char <= 0x1f || char == 0x7f:
			writeCSSHexEscape(&escaped, char)
		case (index == 0 || index == 1 && strings.HasPrefix(value, "-")) && char >= '0' && char <= '9':
			writeCSSHexEscape(&escaped, char)
		case value == "-":
			escaped.WriteString(`\-`)
		case char >= 0x80 || char == '-' || char == '_' ||
			char >= '0' && char <= '9' || char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z':
			escaped.WriteRune(char)
		default:
			escaped.WriteByte('\\')
			escaped.WriteRune(char)
		}
	}
	return escaped.String()
}

func writeCSSHexEscape(out *strings.Builder, char rune) {
	out.WriteByte('\\')
	out.WriteString(strconv.FormatInt(int64(char), 16))
	out.WriteByte(' ')
}

func (s *webScreen) modelView() *webScreen {
	if s == nil {
		return nil
	}
	view := *s
	view.Binding = contracts.WebBinding{URL: displayWebURL(s.Binding.URL)}
	view.Title = screenText(s.Title)
	view.Nodes = make([]webNode, len(s.Nodes))
	for i := range view.Nodes {
		node := s.Nodes[i]
		node.FrameURL = displayWebURL(node.FrameURL)
		if node.Protected || node.Editable {
			node.Text = ""
		} else {
			text := node.Text
			node.Text = screenText(text)
			if node.Text != text || sensitiveText(text) {
				node.TextTruncated = true
			}
		}
		view.Nodes[i] = node
	}
	return &view
}

func (s *webScreen) observedText() []observedText {
	var values []observedText
	for _, node := range s.Nodes {
		if node.ID == "" || node.Protected || node.Editable || node.Text == "" || node.TextTruncated {
			continue
		}
		selector, err := s.selector(node.Ref)
		if err == nil && selector.Steps[0].Kind == "css" {
			values = append(values, observedText{Ref: node.Ref, ID: node.ID, Text: node.Text})
		}
	}
	return values
}
