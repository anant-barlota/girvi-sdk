package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/anant-barlota/girvi-sdk/plugin"
	"github.com/anant-barlota/girvi-sdk/plugin/manifest"
	"github.com/anant-barlota/girvi-sdk/plugin/plugintest"
)

var settings = func() Settings {
	s := DefaultSettings()
	s.URL, s.Token = "https://hooks.example.com/in", ptr("t0ken")
	return s
}()

func ptr(s string) *string { return &s }

func sent(t *testing.T, r plugin.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func init() { now = func() time.Time { return time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC) } }

// A new loan is posted, remembered and given a reminder; a retry of the same
// event changes nothing more.
func TestLoanCreated(t *testing.T) {
	h := plugintest.New()
	in := plugintest.Event(t, plugin.EventLoanCreated, settings)
	if out := handle(h, in); out.Kind != "ok" || out.Note != "Sent (HTTP 200). Open loans: 1." {
		t.Fatalf("outcome %+v", out)
	}
	r := h.Requests[0]
	m := sent(t, r)
	if r.Headers["Authorization"] != "Bearer t0ken" || r.Headers["Idempotency-Key"] != in.DeliveryID || m["loan"] != "F-1024" || m["customer"] != "Asha Patel" {
		t.Fatalf("request %+v %v", r.Headers, m)
	}
	if _, shared := m["phone"]; shared {
		t.Error("the phone was sent without share_phone")
	}
	if len(h.Wakes) != 1 || h.Wakes[0].At != now().Add(30*24*time.Hour).Unix() || string(h.Storage[openKey]) != "1" {
		t.Fatalf("wakes %+v storage %v", h.Wakes, h.Keys())
	}

	in.Attempt = 2
	handle(h, in)
	if len(h.Wakes) != 1 || string(h.Storage[openKey]) != "1" {
		t.Errorf("a retry counted or scheduled again: wakes %+v open %s", h.Wakes, h.Storage[openKey])
	}
}

func TestPhoneOnlyWhenShared(t *testing.T) {
	h := plugintest.New()
	handle(h, plugintest.Event(t, plugin.EventPaymentReceived, func() Settings { s := settings; s.SharePhone = true; return s }()))
	if m := sent(t, h.Requests[0]); m["phone"] != "+919876543210" || m["amount"] != "₹10,350.00" {
		t.Errorf("sent %v", m)
	}
}

// Send test is posted, but its made-up loan is not remembered.
func TestSendTest(t *testing.T) {
	h := plugintest.New()
	in := plugintest.Event(t, plugin.EventLoanCreated, settings)
	in.Kind = plugin.KindTest
	if out := handle(h, in); out.Kind != "ok" || len(h.Requests) != 1 || len(h.Wakes) != 0 || len(h.Storage) != 0 {
		t.Fatalf("outcome %+v wakes %v storage %v", out, h.Wakes, h.Keys())
	}
}

// The reminder is sent for a loan still open, with a phone notification if
// asked, and not for one redeemed in the meantime.
func TestReminders(t *testing.T) {
	h := plugintest.New()
	handle(h, plugintest.Event(t, plugin.EventLoanCreated, settings))
	loanID := h.Wakes[0].Payload

	wake := plugintest.WakeInput(t, loanID, func() Settings { s := settings; s.NtfyTopic = ptr("bk-moolchand"); return s }())
	if out := handle(h, wake); out.Kind != "ok" {
		t.Fatalf("reminder %+v", out)
	}
	ntfy, reminder := h.Requests[1], h.Requests[2]
	if ntfy.URL != "https://ntfy.sh/bk-moolchand" || string(ntfy.Body) != "Loan F-1024 is still open after 30 days." {
		t.Errorf("ntfy %+v %s", ntfy, ntfy.Body)
	}
	if m := sent(t, reminder); m["event"] != "reminder" || m["loan"] != "F-1024" {
		t.Errorf("reminder %v", m)
	}

	handle(h, plugintest.Event(t, plugin.EventLoanRedeemed, settings))
	if string(h.Storage[openKey]) != "0" {
		t.Errorf("open after redemption: %s", h.Storage[openKey])
	}
	before := len(h.Requests)
	if out := handle(h, wake); out.Kind != "ok" || len(h.Requests) != before {
		t.Errorf("a reminder for a redeemed loan: %+v, %d requests", out, len(h.Requests)-before)
	}
}

// The plugin decides what each answer means, and backs off on retries.
func TestOutcomes(t *testing.T) {
	for _, c := range []struct {
		answer  plugin.Response
		attempt int
		kind    string
		retryIn int
	}{
		{plugin.Response{Status: 204}, 1, "ok", 0},
		{plugin.Response{Status: 401}, 1, "blocked", 0},
		{plugin.Response{Status: 503}, 1, "retry", 60},
		{plugin.Response{Status: 429}, 3, "retry", 240},
		{plugin.Response{Error: "timed out"}, 9, "retry", 3600},
		{plugin.Response{Status: 422}, 1, "failed", 0},
	} {
		h := plugintest.New()
		h.Respond(c.answer)
		in := plugintest.Event(t, plugin.EventPaymentReceived, settings)
		in.Attempt = c.attempt
		if out := handle(h, in); out.Kind != c.kind || out.RetryInSeconds != c.retryIn {
			t.Errorf("%+v on attempt %d: %+v", c.answer, c.attempt, out)
		}
	}
}

// Girvi checks each value against plugin.json when the shop saves it, so a
// value the plugin cannot use never reaches it.
func TestSettingsAreCheckedWhenSaved(t *testing.T) {
	raw, err := os.ReadFile("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		values   map[string]any
		key, msg string
	}{
		"no URL":    {map[string]any{}, "url", "Required"},
		"not a URL": {map[string]any{"url": "hooks.example.com"}, "url", "Must be a full address"},
		"no days":   {map[string]any{"url": "https://x.example", "reminder_days": float64(0)}, "reminder_days", "Must be at least 1"},
		"too many":  {map[string]any{"url": "https://x.example", "reminder_days": float64(400)}, "reminder_days", "Must be at most 365"},
		"bad topic": {map[string]any{"url": "https://x.example", "ntfy_topic": "my topic!"}, "ntfy_topic", "Not in the expected form"},
	} {
		if got := m.Settings.Check(c.values)[c.key]; !strings.HasPrefix(got, c.msg) {
			t.Errorf("%s: %q, want %q", name, got, c.msg)
		}
	}
	if p := m.Settings.Check(map[string]any{"url": "https://x.example", "reminder_days": float64(7), "ntfy_topic": "bk-moolchand"}); p != nil {
		t.Errorf("good settings refused: %v", p)
	}
}
