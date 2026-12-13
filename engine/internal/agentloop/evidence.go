package agentloop

// A report can link to evidence returned by a tool in this session.
func reportEvidence(result map[string]any, calls []ToolCall) []EvidenceRef {
	observed := make(map[EvidenceRef]bool)
	for _, call := range calls {
		for _, ref := range call.Evidence {
			observed[ref] = true
		}
	}
	var links []EvidenceRef
	for _, ref := range evidenceRefs(result) {
		if observed[ref] {
			links = append(links, ref)
		}
	}
	return links
}

func evidenceRefs(result any) []EvidenceRef {
	refs := []EvidenceRef{}
	seen := map[string]bool{}
	var walk func(value any)
	add := func(kind, ref string) {
		if ref == "" {
			return
		}
		key := kind + "\x00" + ref
		if seen[key] {
			return
		}
		seen[key] = true
		refs = append(refs, EvidenceRef{Kind: kind, Ref: ref})
	}
	walk = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, item := range typed {
				switch key {
				case "runId":
					if text, ok := item.(string); ok {
						add("run", text)
					}
				case "runIds":
					if list, ok := item.([]any); ok {
						for _, entry := range list {
							if text, ok := entry.(string); ok {
								add("run", text)
							}
						}
					}
				case "flowId":
					if text, ok := item.(string); ok {
						add("flow", text)
					}
				case "path":
					if text, ok := item.(string); ok {
						add("file", text)
					}
				case "evidenceId":
					if text, ok := item.(string); ok {
						add("evidence", text)
					}
				}
				walk(item)
			}
		case []any:
			for _, item := range typed {
				walk(item)
			}
		}
	}
	walk(result)
	return refs
}

func mergeEvidenceRefs(lists ...[]EvidenceRef) []EvidenceRef {
	seen := map[string]bool{}
	out := []EvidenceRef{}
	for _, list := range lists {
		for _, ref := range list {
			key := ref.Kind + "\x00" + ref.Ref
			if ref.Ref == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, ref)
		}
	}
	return out
}
