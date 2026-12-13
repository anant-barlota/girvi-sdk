package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/anant-barlota/girvi-sdk/plugin"
	"github.com/anant-barlota/girvi-sdk/plugin/manifest"
	"github.com/anant-barlota/girvi-sdk/plugin/plugintest"
)

func ptr(s string) *string { return &s }

// to is the settings with only the URL filled in, as Girvi would give them.
func to(url string, edit ...func(*Settings)) Settings {
	s := DefaultSettings()
	s.URL = url
	for _, e := range edit {
		e(&s)
	}
	return s
}

func TestPostsSignedEvents(t *testing.T) {
	h := plugintest.New()
	out := handle(h, plugintest.Event(t, plugin.EventLoanCreated, to("https://hooks.example.com/in", func(s *Settings) { s.SigningSecret = ptr("s3cret") })))
	if out.Kind != "ok" {
		t.Fatalf("outcome %+v", out)
	}
	r := h.Requests[0]
	if r.Method != "POST" || r.URL != "https://hooks.example.com/in" || r.Headers["X-Girvi-Event"] != plugin.EventLoanCreated {
		t.Fatalf("request %+v", r)
	}
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(r.Headers["X-Girvi-Timestamp"] + "."))
	mac.Write(r.Body)
	if want := "v1=" + hex.EncodeToString(mac.Sum(nil)); r.Headers["X-Girvi-Signature"] != want {
		t.Errorf("signature %q, want %q", r.Headers["X-Girvi-Signature"], want)
	}
}

// The plugin decides what each answer means.
func TestOutcomes(t *testing.T) {
	for status, want := range map[int]string{204: "ok", 302: "blocked", 401: "blocked", 404: "blocked", 422: "failed", 429: "retry", 503: "retry"} {
		h := plugintest.New()
		h.Respond(plugin.Response{Status: status, Body: []byte("token Bearer abc12345")})
		out := handle(h, plugintest.Event(t, plugin.EventPaymentReceived, to("https://hooks.example.com", func(s *Settings) { s.AuthHeader = ptr("Bearer abc12345") })))
		if out.Kind != want {
			t.Errorf("HTTP %d: %+v, want %s", status, out, want)
		}
		if strings.Contains(out.Note, "abc12345") {
			t.Errorf("HTTP %d: the note repeats a secret: %s", status, out.Note)
		}
	}
	h := plugintest.New()
	h.Respond(plugin.Response{Error: "connection refused"})
	if out := handle(h, plugintest.Event(t, plugin.EventLoanRedeemed, to("https://hooks.example.com"))); out.Kind != "retry" {
		t.Errorf("no answer from the receiver: %+v", out)
	}
}

func TestSettingsProblemsBlock(t *testing.T) {
	for name, settings := range map[string]Settings{
		"no URL":       to(""),
		"plain public": to("http://example.com"),
	} {
		if out := handle(plugintest.New(), plugintest.Event(t, plugin.EventLoanCreated, settings)); out.Kind != "blocked" {
			t.Errorf("%s: %+v", name, out)
		}
	}
	// Plain http is fine on the shop's own network, or when the shop allows it.
	for name, settings := range map[string]Settings{
		"own network": to("http://192.168.1.20:8080/in"),
		"allowed":     to("http://example.com", func(s *Settings) { s.AllowPlainHTTP = true }),
	} {
		if out := handle(plugintest.New(), plugintest.Event(t, plugin.EventLoanCreated, settings)); out.Kind != "ok" {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

// A URL that is not http or https is refused when the shop saves it, by
// plugin.json, so the plugin never sees one.
func TestURLIsCheckedWhenSaved(t *testing.T) {
	raw, err := os.ReadFile("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for url, want := range map[string]string{
		"ftp://example.com/in":      "Must start with https:// or http://",
		"hooks.example.com/in":      "Must be a full address",
		"https://hooks.example.com": "",
	} {
		if got := m.Settings.Check(map[string]any{"url": url})["url"]; !strings.HasPrefix(got, want) || (want == "" && got != "") {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
	if got := m.Settings.Check(map[string]any{})["url"]; got != manifest.Required {
		t.Errorf("no URL: %q", got)
	}
}

func TestCustomerDetailsCanBeLeftOut(t *testing.T) {
	h := plugintest.New()
	handle(h, plugintest.Event(t, plugin.EventLoanCreated, to("https://hooks.example.com", func(s *Settings) { s.IncludeCustomerDetails = false })))
	body := string(h.Requests[0].Body)
	if strings.Contains(body, "Asha") || strings.Contains(body, "43210") {
		t.Errorf("customer details were sent: %s", body)
	}
}

func TestAuctionEventsArePosted(t *testing.T) {
	for _, event := range []string{plugin.EventLoanAuctioned, plugin.EventAuctionNoticeSent} {
		h := plugintest.New()
		out := handle(h, plugintest.Event(t, event, to("https://hooks.example.com")))
		if out.Kind != "ok" || len(h.Requests) != 1 {
			t.Fatalf("%s: outcome=%+v requests=%d", event, out, len(h.Requests))
		}
		if got := h.Requests[0].Headers["X-Girvi-Event"]; got != event {
			t.Errorf("%s: X-Girvi-Event = %q, want %q", event, got, event)
		}
	}
}
