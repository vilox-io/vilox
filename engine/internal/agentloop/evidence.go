package agentloop

// A report can link to evidence returned by a tool in this session.
func reportEvidence(result map[string]any, calls []ToolCall) []EvidenceRef {
	observed := make(map[EvidenceRef]EvidenceRef)
	for _, call := range calls {
		for _, ref := range call.Evidence {
			observed[ref.identity()] = ref
		}
	}
	var links []EvidenceRef
	for _, ref := range evidenceRefs(result) {
		if matched, ok := observed[ref.identity()]; ok {
			links = append(links, matched)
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

// Observations carry a typed reference and their JSON body also exposes a
// generic evidenceId. Both identify the same stored artifact.
func (ref EvidenceRef) identity() EvidenceRef {
	if ref.Kind == "tree" || ref.Kind == "screenshot" {
		ref.Kind = "evidence"
	}
	return ref
}

func mergeEvidenceRefs(lists ...[]EvidenceRef) []EvidenceRef {
	seen := map[EvidenceRef]bool{}
	out := []EvidenceRef{}
	for _, list := range lists {
		for _, ref := range list {
			key := ref.identity()
			if ref.Ref == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, ref)
		}
	}
	return out
}
