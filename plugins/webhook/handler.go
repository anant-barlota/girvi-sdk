// The webhook plugin posts loan events as signed JSON to a URL each firm
// chooses. Nothing in this file knows about WebAssembly: handle is an ordinary
// function, tested natively in handler_test.go.
package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/anant-barlota/girvi-sdk/plugin"
)

var now = time.Now

// target checks the URL a firm configured. Girvi has already checked it is a
// full http or https address (plugin.json); what is left depends on two
// settings together. A problem the shop can fix is reported as blocked, so the
// event waits and is sent once the setting is right.
func target(s Settings) (*url.URL, string) {
	u, err := url.Parse(strings.TrimSpace(s.URL))
	if err != nil || u.Host == "" {
		return nil, "enter the webhook URL in the settings"
	}
	if u.Scheme == "http" && !onOwnNetwork(u.Hostname()) && !s.AllowPlainHTTP {
		return nil, "the webhook URL uses plain http, so customer details would travel unencrypted. Use https, or turn on \"Allow plain http\" under Advanced"
	}
	return u, ""
}

func onOwnNetwork(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsLoopback() || ip.IsPrivate())
}

// handle is called for each event listed in plugin.json "events", and for
// Send test.
func handle(h plugin.Host, in plugin.Input) plugin.Outcome {
	s, err := ReadSettings(in)
	if err != nil {
		return plugin.Failed(err.Error())
	}
	u, problem := target(s)
	if problem != "" {
		return plugin.Blocked(problem)
	}
	secret, auth := text(s.SigningSecret), strings.TrimSpace(text(s.AuthHeader))

	body, id, typ, err := build(in, s.IncludeCustomerDetails)
	if err != nil {
		return plugin.Failed(err.Error())
	}

	timestamp := strconv.FormatInt(now().Unix(), 10)
	headers := map[string]string{
		"Content-Type":      "application/json",
		"User-Agent":        "Girvi-Webhook",
		"X-Girvi-Delivery":  id,
		"X-Girvi-Event":     typ,
		"X-Girvi-Timestamp": timestamp,
	}
	if secret != "" {
		headers["X-Girvi-Signature"] = sign(secret, timestamp, body)
	}
	if auth != "" {
		headers["Authorization"] = auth
	}

	resp := h.HTTP(plugin.Request{Method: "POST", URL: u.String(), Headers: headers, Body: body})
	if resp.Error != "" {
		return plugin.Retry(300, fmt.Sprintf("could not reach %s://%s%s: %s", u.Scheme, u.Host, u.Path, resp.Error))
	}
	snippet := resp.Body
	if len(snippet) > 512 {
		snippet = snippet[:512]
	}
	return classify(resp.Status, u, scrub(snippet, secret, auth))
}

// text is an optional setting's value, or "" when the shop left it empty.
func text(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// build adds the firm to the event and leaves out the customer's details unless
// the shop chose to share them. Numbers are kept exactly as the host sent them.
func build(in plugin.Input, includeDetails bool) (body []byte, id, typ string, err error) {
	dec := json.NewDecoder(bytes.NewReader(in.Event))
	dec.UseNumber()
	var env map[string]any
	if err := dec.Decode(&env); err != nil {
		return nil, "", "", fmt.Errorf("could not read the event: %v", err)
	}
	id, _ = env["id"].(string)
	typ, _ = env["type"].(string)
	if id == "" || typ == "" {
		return nil, "", "", fmt.Errorf("the event has no id or type")
	}
	env["firm"] = in.Firm
	if !includeDetails {
		if data, ok := env["data"].(map[string]any); ok {
			if c, ok := data["customer"].(map[string]any); ok {
				data["customer"] = map[string]any{"id": c["id"]}
			}
		}
	}
	body, err = json.Marshal(env)
	return body, id, typ, err
}

// scrub hides anything this plugin was given as a secret from text that came
// back from the receiver.
func scrub(text []byte, secrets ...string) []byte {
	out := string(text)
	for _, secret := range secrets {
		secret = strings.TrimSpace(secret)
		parts := []string{secret}
		if _, credential, found := strings.Cut(secret, " "); found {
			parts = append(parts, strings.TrimSpace(credential))
		}
		for _, p := range parts {
			if len(p) >= 4 {
				out = strings.ReplaceAll(out, p, "[hidden]")
			}
		}
	}
	return []byte(out)
}

// sign is HMAC-SHA256, keyed with the secret, over the timestamp, a dot and the
// exact body.
func sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "v1=" + hex.EncodeToString(mac.Sum(nil))
}

// classify decides what the receiver's answer means. This is the plugin's own
// policy; the host only records the outcome.
func classify(status int, u *url.URL, body []byte) plugin.Outcome {
	switch {
	case status >= 200 && status < 300:
		return plugin.OK(fmt.Sprintf("HTTP %d from %s", status, u.Host))
	case status >= 300 && status < 400:
		return plugin.Blocked(fmt.Sprintf("the webhook URL redirects (HTTP %d). Enter the address it redirects to", status))
	case status == 401, status == 403:
		return plugin.Blocked(fmt.Sprintf("the receiver refused the request (HTTP %d). Check the signing secret and the authorization header%s", status, reason(body)))
	case status == 404, status == 410:
		return plugin.Blocked(fmt.Sprintf("the receiver says that address does not exist (HTTP %d). Check the webhook URL", status))
	case status == 408, status == 425, status == 429, status >= 500:
		return plugin.Retry(300, fmt.Sprintf("the receiver is busy or unavailable (HTTP %d)", status))
	default:
		return plugin.Failed(fmt.Sprintf("the receiver refused this event (HTTP %d)%s", status, reason(body)))
	}
}

func reason(body []byte) string {
	s := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, string(body))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	if s == "" {
		return ""
	}
	return ": " + s
}
