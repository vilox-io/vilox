package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	credentialEnvironment = "NOTIFY_LOOPBACK_CREDENTIAL"
	inputLimit            = 1 << 20
	responseLimit         = 64 << 10
	contentLimit          = 64 << 10
	recipientLimit        = 32
	receiptLimit          = 512
	invokeRPCBudget       = 2 * time.Minute
	returnReserve         = 5 * time.Second
	sendBudget            = invokeRPCBudget - returnReserve
	requestTimeout        = 15 * time.Second
	dialTimeout           = 5 * time.Second
	responseHeaderTimeout = 10 * time.Second
	notSentCode           = "NOTIFY_NOT_SENT"
)

type codedError string

func (failure codedError) Error() string { return string(failure) }

func fail(code string) error { return codedError(code) }

var errorCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,95}$`)

type previewInput struct {
	Target  string `json:"target"`
	Content string `json:"content"`
}

type deliveryPlan struct {
	Version        int      `json:"version"`
	Target         string   `json:"target"`
	TargetID       string   `json:"targetId"`
	TargetRevision string   `json:"targetRevision"`
	Recipients     []string `json:"recipients"`
	Content        string   `json:"content"`
	ContentDigest  string   `json:"contentDigest"`
}

type sendInput struct {
	Plan deliveryPlan `json:"plan"`
}

type targetSnapshot struct {
	TargetID   string   `json:"targetId"`
	Revision   string   `json:"revision"`
	Recipients []string `json:"recipients"`
}

type previewOutput struct {
	Plan    deliveryPlan `json:"plan"`
	Preview string       `json:"preview"`
}

type deliveryRequest struct {
	Recipient      string `json:"recipient"`
	Content        string `json:"content"`
	TargetID       string `json:"targetId"`
	TargetRevision string `json:"targetRevision"`
}

type deliveryReply struct {
	Accepted  *bool  `json:"accepted,omitempty"`
	Receipt   string `json:"receipt,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
}

type confirmation struct {
	Recipient string `json:"recipient"`
	Receipt   string `json:"receipt"`
}

type deliveryFailure struct {
	Recipient string `json:"recipient"`
	Code      string `json:"code"`
}

type sendOutput struct {
	Status    string            `json:"status"`
	Confirmed []confirmation    `json:"confirmed"`
	Failed    []deliveryFailure `json:"failed"`
	Unknown   []deliveryFailure `json:"unknown"`
	Summary   string            `json:"summary"`
}

type recipientOutcome struct {
	kind      string
	recipient string
	detail    string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	stop()
	if err == nil {
		return
	}
	code := "PLUGIN_COMMAND_EXECUTION_FAILED"
	var failure codedError
	if errors.As(err, &failure) {
		code = string(failure)
	}
	fmt.Fprintln(os.Stderr, "VILOX_PLUGIN_ERROR="+code)
	os.Exit(1)
}

func run(ctx context.Context, args []string, input io.Reader, output io.Writer) error {
	if len(args) != 1 {
		return fail("PLUGIN_COMMAND_INVALID")
	}
	// Keep the destination and bearer in one operator-supplied secret.
	var account struct{ Origin, Token string }
	value := os.Getenv(credentialEnvironment)
	if value == "" {
		return fail("NOTIFY_CREDENTIAL_MISSING")
	}
	if json.Unmarshal([]byte(value), &account) != nil || account.Token == "" || account.Token != strings.TrimSpace(account.Token) || strings.ContainsAny(account.Token, "\r\n\x00") {
		return fail("NOTIFY_CREDENTIAL_INVALID")
	}
	origin, err := loopbackTarget(account.Origin)
	if err != nil {
		return fail("NOTIFY_CREDENTIAL_INVALID")
	}
	switch args[0] {
	case "preview":
		result, err := preview(ctx, input, origin, account.Token)
		if err != nil {
			return err
		}
		return writeJSON(output, result)
	case "send":
		result, err := send(ctx, input, origin, account.Token)
		if err != nil {
			return err
		}
		return writeJSON(output, result)
	default:
		return fail("PLUGIN_COMMAND_INVALID")
	}
}

func preview(ctx context.Context, input io.Reader, origin, token string) (previewOutput, error) {
	var request previewInput
	if err := decodeJSON(input, &request); err != nil {
		return previewOutput{}, fail("PLUGIN_COMMAND_INPUT_INVALID")
	}
	target, err := loopbackTarget(request.Target)
	if err != nil {
		return previewOutput{}, err
	}
	if err := validateContent(request.Content, token); err != nil {
		return previewOutput{}, err
	}
	if target != origin {
		return previewOutput{}, fail("NOTIFY_CREDENTIAL_ORIGIN_MISMATCH")
	}
	client, transport := loopbackClient()
	defer transport.CloseIdleConnections()
	snapshot, err := fetchTarget(ctx, client, target, token)
	if err != nil {
		return previewOutput{}, err
	}
	plan := buildPlan(target, snapshot, request.Content)
	return previewOutput{Plan: plan, Preview: formatPreview(plan)}, nil
}

func send(ctx context.Context, input io.Reader, origin, token string) (sendOutput, error) {
	var request sendInput
	if err := decodeJSON(input, &request); err != nil {
		return sendOutput{}, fail("PLUGIN_COMMAND_INPUT_INVALID")
	}
	target, err := validatePlan(request.Plan, token)
	if err != nil {
		return sendOutput{}, err
	}
	if target != origin {
		return sendOutput{}, fail("NOTIFY_CREDENTIAL_ORIGIN_MISMATCH")
	}
	sendCtx, cancelSend, err := boundedSendContext(ctx)
	if err != nil {
		return sendOutput{}, err
	}
	defer cancelSend()
	client, transport := loopbackClient()
	defer transport.CloseIdleConnections()
	snapshot, err := fetchTarget(sendCtx, client, target, token)
	if err != nil {
		return sendOutput{}, err
	}
	if !sameTarget(request.Plan, snapshot) {
		return sendOutput{}, fail("NOTIFY_TARGET_CHANGED")
	}
	result := sendOutput{
		Confirmed: []confirmation{},
		Failed:    []deliveryFailure{},
		Unknown:   []deliveryFailure{},
	}
	for index, recipient := range request.Plan.Recipients {
		outcome := deliverOnce(sendCtx, client, request.Plan, recipient, token)
		if outcome.kind == "unsent" {
			appendUnsent(&result, request.Plan.Recipients[index:])
			break
		}
		switch outcome.kind {
		case "confirmed":
			result.Confirmed = append(result.Confirmed, confirmation{
				Recipient: outcome.recipient,
				Receipt:   outcome.detail,
			})
		case "failed":
			result.Failed = append(result.Failed, deliveryFailure{
				Recipient: outcome.recipient,
				Code:      outcome.detail,
			})
		default:
			result.Unknown = append(result.Unknown, deliveryFailure{
				Recipient: outcome.recipient,
				Code:      outcome.detail,
			})
		}
	}
	result.Status = outcomeStatus(result)
	result.Summary = formatSummary(result)
	return result, nil
}

func boundedSendContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	now := time.Now()
	if ctx.Err() != nil {
		return nil, func() {}, fail("NOTIFY_SEND_BUDGET_INSUFFICIENT")
	}
	deadline := now.Add(sendBudget)
	if parentDeadline, ok := ctx.Deadline(); ok {
		bounded := parentDeadline.Add(-returnReserve)
		if bounded.Before(deadline) {
			deadline = bounded
		}
	}
	if !deadline.After(now) {
		return nil, func() {}, fail("NOTIFY_SEND_BUDGET_INSUFFICIENT")
	}
	sendCtx, cancel := context.WithDeadline(ctx, deadline)
	return sendCtx, cancel, nil
}

func requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, requestTimeout)
}

func appendUnsent(result *sendOutput, recipients []string) {
	for _, recipient := range recipients {
		result.Failed = append(result.Failed, deliveryFailure{
			Recipient: recipient,
			Code:      notSentCode,
		})
	}
}

func loopbackTarget(raw string) (string, error) {
	if raw == "" || len(raw) > 2048 {
		return "", fail("NOTIFY_TARGET_INVALID")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Opaque != "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" ||
		parsed.RawPath != "" || parsed.Path != "" && parsed.Path != "/" {
		return "", fail("NOTIFY_TARGET_INVALID")
	}
	if parsed.Host == "" || parsed.Port() == "" {
		return "", fail("NOTIFY_TARGET_INVALID")
	}
	address := net.ParseIP(parsed.Hostname())
	if address == nil || !address.IsLoopback() {
		return "", fail("NOTIFY_TARGET_LOOPBACK_REQUIRED")
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port < 1 || port > 65535 {
		return "", fail("NOTIFY_TARGET_INVALID")
	}
	parsed.Path = ""
	parsed.RawPath = ""
	return parsed.String(), nil
}

func loopbackClient() (*http.Client, *http.Transport) {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: -1}).DialContext,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: responseHeaderTimeout,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, transport
}

func fetchTarget(ctx context.Context, client *http.Client, target, token string) (targetSnapshot, error) {
	requestCtx, cancel := requestContext(ctx)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target+"/target", nil)
	if err != nil {
		return targetSnapshot{}, fail("NOTIFY_TARGET_INVALID")
	}
	authorize(request, token)
	response, err := client.Do(request)
	if err != nil {
		return targetSnapshot{}, fail("NOTIFY_TARGET_UNAVAILABLE")
	}
	defer response.Body.Close()
	body, err := readBounded(response.Body)
	if err != nil || response.StatusCode < 200 || response.StatusCode >= 300 {
		return targetSnapshot{}, fail("NOTIFY_TARGET_UNAVAILABLE")
	}
	var snapshot targetSnapshot
	if err := decodeBytes(body, &snapshot); err != nil {
		return targetSnapshot{}, fail("NOTIFY_TARGET_RESPONSE_INVALID")
	}
	if err := validateSnapshot(snapshot, token, "NOTIFY_CREDENTIAL_IN_RESPONSE"); err != nil {
		return targetSnapshot{}, err
	}
	return snapshot, nil
}

func authorize(request *http.Request, token string) {
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("User-Agent", "vilox-notify-loopback")
}

func validateSnapshot(snapshot targetSnapshot, token, credentialCode string) error {
	if snapshot.TargetID == "" || snapshot.TargetID != strings.TrimSpace(snapshot.TargetID) ||
		len(snapshot.TargetID) > 256 || hasControl(snapshot.TargetID) ||
		snapshot.Revision == "" || snapshot.Revision != strings.TrimSpace(snapshot.Revision) ||
		len(snapshot.Revision) > 256 || hasControl(snapshot.Revision) {
		return fail("NOTIFY_TARGET_RESPONSE_INVALID")
	}
	if strings.Contains(snapshot.TargetID, token) || strings.Contains(snapshot.Revision, token) {
		return fail(credentialCode)
	}
	if len(snapshot.Recipients) == 0 || len(snapshot.Recipients) > recipientLimit {
		return fail("NOTIFY_TARGET_RESPONSE_INVALID")
	}
	seen := make(map[string]bool, len(snapshot.Recipients))
	for _, recipient := range snapshot.Recipients {
		if recipient == "" || recipient != strings.TrimSpace(recipient) ||
			len(recipient) > 128 || hasControl(recipient) || seen[recipient] {
			return fail("NOTIFY_TARGET_RESPONSE_INVALID")
		}
		if strings.Contains(recipient, token) {
			return fail(credentialCode)
		}
		seen[recipient] = true
	}
	return nil
}

func hasControl(value string) bool {
	return strings.ContainsAny(value, "\x00\r\n\t")
}

func validateContent(content, token string) error {
	if content == "" || len(content) > contentLimit {
		return fail("NOTIFY_CONTENT_INVALID")
	}
	if strings.Contains(content, token) {
		return fail("NOTIFY_CREDENTIAL_IN_INPUT")
	}
	return nil
}

func validatePlan(plan deliveryPlan, token string) (string, error) {
	if plan.Version != 1 {
		return "", fail("NOTIFY_PLAN_INVALID")
	}
	target, err := loopbackTarget(plan.Target)
	if err != nil {
		return "", err
	}
	if target != plan.Target {
		return "", fail("NOTIFY_PLAN_INVALID")
	}
	if err := validateContent(plan.Content, token); err != nil {
		return "", err
	}
	if plan.ContentDigest != contentDigest(plan.Content) {
		return "", fail("NOTIFY_PLAN_INVALID")
	}
	snapshot := targetSnapshot{
		TargetID:   plan.TargetID,
		Revision:   plan.TargetRevision,
		Recipients: plan.Recipients,
	}
	if err := validateSnapshot(snapshot, token, "NOTIFY_CREDENTIAL_IN_INPUT"); err != nil {
		if err.Error() == "NOTIFY_TARGET_RESPONSE_INVALID" {
			return "", fail("NOTIFY_PLAN_INVALID")
		}
		return "", err
	}
	return target, nil
}

func buildPlan(target string, snapshot targetSnapshot, content string) deliveryPlan {
	return deliveryPlan{
		Version:        1,
		Target:         target,
		TargetID:       snapshot.TargetID,
		TargetRevision: snapshot.Revision,
		Recipients:     slices.Clone(snapshot.Recipients),
		Content:        content,
		ContentDigest:  contentDigest(content),
	}
}

func sameTarget(plan deliveryPlan, snapshot targetSnapshot) bool {
	return plan.TargetID == snapshot.TargetID &&
		plan.TargetRevision == snapshot.Revision &&
		slices.Equal(plan.Recipients, snapshot.Recipients)
}

func contentDigest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func formatPreview(plan deliveryPlan) string {
	var preview strings.Builder
	fmt.Fprintf(&preview, "Target: %s\n", plan.Target)
	fmt.Fprintf(&preview, "Target ID: %s\n", plan.TargetID)
	fmt.Fprintf(&preview, "Target revision: %s\n", plan.TargetRevision)
	fmt.Fprintf(&preview, "Recipients: %s\n", strings.Join(plan.Recipients, ", "))
	fmt.Fprintf(&preview, "Content digest: %s\n", plan.ContentDigest)
	fmt.Fprintf(&preview, "Content:\n%s", plan.Content)
	return preview.String()
}

func deliverOnce(ctx context.Context, client *http.Client, plan deliveryPlan, recipient, token string) recipientOutcome {
	payload, err := json.Marshal(deliveryRequest{
		Recipient:      recipient,
		Content:        plan.Content,
		TargetID:       plan.TargetID,
		TargetRevision: plan.TargetRevision,
	})
	if err != nil {
		return recipientOutcome{kind: "failed", recipient: recipient, detail: "NOTIFY_REQUEST_INVALID"}
	}
	requestCtx, cancel := requestContext(ctx)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, plan.Target+"/deliver", nil)
	if err != nil {
		return recipientOutcome{kind: "failed", recipient: recipient, detail: "NOTIFY_REQUEST_INVALID"}
	}
	if requestCtx.Err() != nil {
		return recipientOutcome{kind: "unsent", recipient: recipient, detail: notSentCode}
	}
	authorize(request, token)
	request.Header.Set("Content-Type", "application/json")
	request.Body = io.NopCloser(bytes.NewReader(payload))
	request.ContentLength = int64(len(payload))
	request.GetBody = nil
	request.Close = true
	response, err := client.Do(request)
	if err != nil {
		return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RECEIPT_LOST"}
	}
	defer response.Body.Close()
	body, err := readBounded(response.Body)
	if err != nil {
		return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RECEIPT_LOST"}
	}
	var reply deliveryReply
	decodeErr := decodeBytes(body, &reply)
	if decodeErr == nil && reply.Accepted != nil && !*reply.Accepted {
		return recipientOutcome{
			kind:      "failed",
			recipient: recipient,
			detail:    safeErrorCode(reply.ErrorCode, token),
		}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if decodeErr == nil && reply.Accepted != nil && *reply.Accepted {
			return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RECEIPT_MISSING"}
		}
		return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RESPONSE_UNCERTAIN"}
	}
	if decodeErr != nil {
		return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RECEIPT_LOST"}
	}
	receipt := strings.TrimSpace(reply.Receipt)
	if receipt == "" {
		return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RECEIPT_MISSING"}
	}
	if len(receipt) > receiptLimit || strings.ContainsAny(receipt, "\x00\r\n") {
		return recipientOutcome{kind: "unknown", recipient: recipient, detail: "NOTIFY_RECEIPT_INVALID"}
	}
	return recipientOutcome{
		kind:      "confirmed",
		recipient: recipient,
		detail:    redact(receipt, token),
	}
}

func safeErrorCode(code, token string) string {
	code = strings.TrimSpace(code)
	if !errorCodePattern.MatchString(code) || code == notSentCode || strings.Contains(code, token) {
		return "NOTIFY_REJECTED"
	}
	return code
}

func redact(value, secret string) string {
	if secret == "" {
		return value
	}
	return strings.ReplaceAll(value, secret, "[REDACTED]")
}

func outcomeStatus(result sendOutput) string {
	if len(result.Unknown) > 0 {
		return "unknown"
	}
	if len(result.Failed) > 0 && len(result.Confirmed) > 0 {
		return "partial"
	}
	if len(result.Failed) > 0 {
		return "failed"
	}
	return "sent"
}

func formatSummary(result sendOutput) string {
	parts := []string{"status=" + result.Status}
	for _, item := range result.Confirmed {
		parts = append(parts, "confirmed "+item.Recipient+"="+item.Receipt)
	}
	for _, item := range result.Failed {
		outcome := "failed"
		if item.Code == notSentCode {
			outcome = "not-sent"
		}
		parts = append(parts, outcome+" "+item.Recipient+"="+item.Code)
	}
	for _, item := range result.Unknown {
		parts = append(parts, "unknown "+item.Recipient+"="+item.Code)
	}
	return strings.Join(parts, "; ")
}

func decodeJSON(input io.Reader, destination any) error {
	data, err := io.ReadAll(io.LimitReader(input, inputLimit+1))
	if err != nil || len(data) > inputLimit {
		return fail("PLUGIN_COMMAND_INPUT_INVALID")
	}
	return decodeBytes(data, destination)
}

func decodeBytes(data []byte, destination any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return fail("PLUGIN_COMMAND_INPUT_INVALID")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fail("PLUGIN_COMMAND_INPUT_INVALID")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fail("PLUGIN_COMMAND_INPUT_INVALID")
	}
	return nil
}

func readBounded(input io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(input, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return nil, errors.New("response unreadable")
	}
	return data, nil
}

func writeJSON(output io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fail("PLUGIN_COMMAND_OUTPUT_INVALID")
	}
	data = append(data, '\n')
	if _, err := output.Write(data); err != nil {
		return fail("PLUGIN_COMMAND_OUTPUT_INVALID")
	}
	return nil
}
