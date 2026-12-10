package harmonysign

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// loginCallbackTimeout bounds the interactive part of signing setup. It is
// generous because the operator may face a captcha or second-factor step.
const loginCallbackTimeout = 10 * time.Minute

// openBrowser asks the desktop to open the login page. Vilox runs on the
// operator's own machine, so the platform opener is the correct mechanism —
// no bundled browser, no driver.
func openBrowser(target string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", target)
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		command = exec.Command("xdg-open", target)
	}
	if err := command.Start(); err != nil {
		return fmt.Errorf("HARMONY_AUTOSIGN_BROWSER_UNAVAILABLE: %w", err)
	}
	return nil
}

func csrfCode() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// callbackResult is what the Huawei OAuth server posts back through the
// operator's browser after a successful login.
type callbackResult struct {
	TempToken string
	SiteID    string
}

// loginURLFor is exposed for the CLI layer so it can print the one-time link
// for operators who need to complete login on another machine.
func loginURLFor(port int, code string) string {
	return fmt.Sprintf("%s/%s?port=%d&appid=%s&code=%s",
		authBaseURL, loginAuthPath, port, loginAppID, code)
}

// browserLogin runs one interactive OAuth round: bind a loopback listener,
// open the system browser at the Huawei login page, and wait for the OAuth
// server to post the tempToken back through the operator's browser. The
// CSRF code binds this exact callback to this exact attempt.
func browserLogin(ctx context.Context, announce func(loginURL string)) (callbackResult, error) {
	code, err := csrfCode()
	if err != nil {
		return callbackResult{}, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return callbackResult{}, fmt.Errorf("HARMONY_AUTOSIGN_CALLBACK_BIND_FAILED: %w", err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	type outcome struct {
		result callbackResult
		err    error
	}
	done := make(chan outcome, 1)

	mux := http.NewServeMux()
	handle := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		params := decodeCallbackParams(r)
		if len(params) == 0 {
			http.Error(w, "login callback missing form", http.StatusBadRequest)
			return
		}
		received := params.Get("code")
		expected := code
		if len(received) != len(expected) || hmac.Equal([]byte(received), []byte(expected)) == false {
			http.Error(w, "invalid csrf code", http.StatusBadRequest)
			return
		}
		tempToken := params.Get("tempToken")
		if tempToken == "" {
			http.Error(w, "login callback missing tempToken", http.StatusBadRequest)
			select {
			case done <- outcome{err: errors.New("HARMONY_AUTOSIGN_LOGIN_CANCELLED")}:
			default:
			}
			return
		}
		// Redirecting to Huawei's own success page mirrors the DevEco flow and
		// gives the operator a clean end state in the browser tab.
		w.Header().Set("Location", authBaseURL+"/"+loginSuccessPath)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusFound)
		select {
		case done <- outcome{result: callbackResult{TempToken: tempToken, SiteID: params.Get("siteId")}}:
		default:
		}
	}
	mux.HandleFunc("/", handle)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		_ = server.Serve(listener)
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	loginURL := loginURLFor(port, code)
	if announce != nil {
		announce(loginURL)
	}
	if err := openBrowser(loginURL); err != nil {
		return callbackResult{}, err
	}

	timer := time.NewTimer(loginCallbackTimeout)
	defer timer.Stop()
	select {
	case result := <-done:
		return result.result, result.err
	case <-timer.C:
		return callbackResult{}, errors.New("HARMONY_AUTOSIGN_LOGIN_TIMEOUT")
	case <-ctx.Done():
		return callbackResult{}, ctx.Err()
	}
}

// decodeCallbackParams accepts the callback in any of the shapes different
// Huawei frontend versions have used: JSON body, multipart form, urlencoded
// form, or plain query parameters.
func decodeCallbackParams(r *http.Request) url.Values {
	params := url.Values{}
	for key, values := range r.URL.Query() {
		for _, value := range values {
			params.Add(key, value)
		}
	}
	if r.Method != http.MethodPost {
		return params
	}
	if err := r.ParseForm(); err == nil {
		for key, values := range r.PostForm {
			for _, value := range values {
				params.Add(key, value)
			}
		}
	}
	contentType := r.Header.Get("Content-Type")
	mediaType, mimeParams, _ := mime.ParseMediaType(contentType)
	switch {
	case strings.Contains(mediaType, "json"):
		var decoded map[string]any
		if json.NewDecoder(r.Body).Decode(&decoded) == nil {
			if nested, ok := decoded["data"].(map[string]any); ok {
				decoded = nested
			}
			for key, value := range decoded {
				if text, ok := value.(string); ok {
					params.Add(key, text)
				}
			}
		}
	case strings.Contains(mediaType, "multipart/form-data"):
		if boundary := mimeParams["boundary"]; boundary != "" {
			reader := multipart.NewReader(r.Body, boundary)
			if form, err := reader.ReadForm(1 << 20); err == nil {
				for key, values := range form.Value {
					for _, value := range values {
						params.Add(key, value)
					}
				}
			}
		}
	}
	return params
}
