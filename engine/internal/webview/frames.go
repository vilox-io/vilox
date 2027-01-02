package webview

import (
	"context"
	"errors"
)

type frameBoundary struct {
	page                                Page
	document, root, host, url, selector string
	roots                               []Root
	child                               FrameDocument
}

func (f frameBoundary) config() map[string]any {
	return map[string]any{"url": f.url, "rootPath": f.roots, "selector": f.selector}
}

func resolveRoot(ctx context.Context, page Page, document, url string, roots []Root) (string, error) {
	raw, err := page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": document, "functionDeclaration": resolveRootFunction, "arguments": []any{valueArg(map[string]any{"url": url, "rootPath": roots})}, "returnByValue": false}, false)
	if err != nil {
		return "", err
	}
	return remoteObject(raw)
}
func bindRoots(ctx context.Context, page Page, document, url string, local []Root, frames []frameBoundary, steps []Root) (Page, string, string, string, []Root, []frameBoundary, error) {
	failed := func(err error) (Page, string, string, string, []Root, []frameBoundary, error) {
		return nil, "", "", "", nil, nil, err
	}
	for _, step := range steps {
		if step.Kind == "shadow" {
			local = append(local, step)
			continue
		}
		root, err := resolveRoot(ctx, page, document, url, local)
		if err != nil {
			return failed(err)
		}
		config := map[string]any{"url": url, "rootPath": local, "selector": step.Selector}
		raw, err := page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": document, "functionDeclaration": frameHostFunction, "arguments": []any{objectArg(root), valueArg(config)}, "returnByValue": false}, false)
		if err != nil {
			return failed(err)
		}
		host, err := remoteObject(raw)
		if err != nil {
			return failed(err)
		}
		child, err := page.FrameDocument(ctx, host, step.ExpectedURL)
		if err != nil {
			return failed(err)
		}
		frames = append(frames, frameBoundary{page: page, document: document, root: root, host: host, url: url, selector: step.Selector, roots: append([]Root{}, local...), child: child})
		page, document, url, local = child.Page, child.ObjectID, step.ExpectedURL, []Root{}
	}
	root, err := resolveRoot(ctx, page, document, url, local)
	if err != nil {
		return failed(err)
	}
	return page, document, url, root, local, frames, nil
}
func frameCall(ctx context.Context, f frameBoundary, function string, args []any, mutation bool) ([]byte, error) {
	return f.page.Call(ctx, "Runtime.callFunctionOn", map[string]any{"objectId": f.document, "functionDeclaration": function, "arguments": append([]any{objectArg(f.root), objectArg(f.host), valueArg(f.config())}, args...), "returnByValue": true}, mutation)
}

// Project all centers in the same order at each frame boundary. Every point
// is scoped to this one read. A short or malformed reply cannot prove hidden.
func projectFrameElements(ctx, wire context.Context, frames []frameBoundary, elements []Element) error {
	type point struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	points := make([]point, len(elements))
	for index, element := range elements {
		box := element.Bounds
		points[index] = point{X: box.X + box.Width/2, Y: box.Y + box.Height/2}
	}
	for depth := len(frames) - 1; depth >= 0; depth-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := frameCall(wire, frames[depth], frameProjectionFunction, []any{valueArg(points)}, false)
		if err != nil {
			return err
		}
		var result struct {
			Current *bool
			Points  []struct {
				X, Y    *float64
				Visible *bool
			}
		}
		if remoteValue(raw, &result) != nil || result.Current == nil || result.Points == nil || len(result.Points) != len(points) {
			return errors.New("WEBVIEW_FRAME_PROJECTION_UNAVAILABLE")
		}
		if !*result.Current {
			return errors.New("WEBVIEW_FRAME_DOM_UNAVAILABLE")
		}
		for index, p := range result.Points {
			if p.X == nil || p.Y == nil || p.Visible == nil {
				return errors.New("WEBVIEW_FRAME_PROJECTION_UNAVAILABLE")
			}
			points[index] = point{X: *p.X, Y: *p.Y}
			elements[index].Visible = elements[index].Visible && *p.Visible
		}
	}
	return nil
}

func projectFramePoint(ctx context.Context, frames []frameBoundary, box Box) (bool, bool, error) {
	x, y := box.X+box.Width/2, box.Y+box.Height/2
	visible, uncovered := true, true
	for index := len(frames) - 1; index >= 0; index-- {
		if err := ctx.Err(); err != nil {
			return false, false, err
		}
		raw, err := frameCall(ctx, frames[index], framePointFunction, []any{valueArg(map[string]any{"x": x, "y": y})}, false)
		if err != nil {
			return false, false, err
		}
		var result struct {
			X, Y               float64
			Visible, Uncovered bool
		}
		if remoteValue(raw, &result) != nil {
			return false, false, errors.New("WEBVIEW_FRAME_PROJECTION_UNAVAILABLE")
		}
		x, y = result.X, result.Y
		visible = visible && result.Visible
		uncovered = uncovered && result.Uncovered
	}
	return visible, uncovered, nil
}
func scrollFrameChain(ctx context.Context, frames []frameBoundary) (scrolled, sent bool, err error) {
	// Check every host before the first effect; a hidden ancestor cannot be
	// repaired by scrolling. Every dispatched scroll belongs to this one input.
	for _, frame := range frames {
		raw, err := frameCall(ctx, frame, frameRenderedFunction, nil, false)
		if err != nil {
			return false, false, err
		}
		var rendered bool
		if remoteValue(raw, &rendered) != nil || !rendered {
			return false, false, errors.New("WEBVIEW_FRAME_NOT_RENDERED")
		}
	}
	for _, frame := range frames {
		raw, err := frameCall(ctx, frame, frameScrollFunction, nil, true)
		if err != nil {
			return scrolled, scrolled || WasSent(err), err
		}
		var result struct{ Phase, Reason string }
		if err := remoteValue(raw, &result); err != nil {
			return scrolled, true, &DispatchError{Sent: true, Code: "WEBVIEW_FRAME_SCROLL_RESULT_UNAVAILABLE", Cause: err}
		}
		switch result.Phase {
		case "completed":
			scrolled = true
		case "rejected":
			return scrolled, true, errors.New("webview frame scroll rejected: " + result.Reason)
		default:
			return scrolled, true, &DispatchError{Sent: true, Code: "WEBVIEW_FRAME_SCROLL_RESULT_UNAVAILABLE"}
		}
	}
	return scrolled, scrolled, nil
}
