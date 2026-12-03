package notification

import "testing"

const bot = "123456789:AAH-abcdefghijklmnopqrstuvwxyz012345"

func TestValidate(t *testing.T) {
	ok := []struct {
		c      Channel
		secret string
	}{
		{Channel{Kind: Gotify, Name: " Gotify ", Settings: Settings{URL: "https://gotify.example.com/"}, Events: []EventType{TaskFailed, DeploymentFailed, TaskFailed}}, "AbCdEf123456"},
		{Channel{Kind: Telegram, Name: "Équipe", Settings: Settings{ChatID: "-1001234567890"}, Events: []EventType{DeploymentBlocked}}, bot},
		{Channel{Kind: Telegram, Name: "Canal", Settings: Settings{ChatID: "@deployops_ops"}, Events: []EventType{DeploymentBlocked}}, bot},
		{Channel{Kind: Email, Name: "Ops", Settings: Settings{Recipients: []string{"Ops <OPS@example.com>", "ops@example.com", "dev@example.com"}}, Events: []EventType{CertificateExpiring}}, ""},
		{Channel{Kind: Webhook, Name: "CI", Settings: Settings{URL: "https://hooks.example.com/deployops?x=1"}, Events: EventTypes}, "0123456789abcdef"},
	}
	for i, o := range ok {
		c, err := Validate(o.c, o.secret, false, false)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		switch i {
		case 0:
			if c.Name != "Gotify" || c.Settings.URL != "https://gotify.example.com" || len(c.Events) != 2 || c.Events[0] != DeploymentFailed {
				t.Fatalf("normalized %+v", c)
			}
		case 3:
			if len(c.Settings.Recipients) != 2 || c.Settings.Recipients[0] != "ops@example.com" {
				t.Fatalf("recipients %+v", c.Settings.Recipients)
			}
		}
	}
	bad := []struct {
		c      Channel
		secret string
		has    bool
	}{
		{Channel{Kind: "slack", Name: "x", Events: EventTypes}, "", false},
		{Channel{Kind: Gotify, Name: "", Settings: Settings{URL: "https://g.example.com"}, Events: EventTypes}, "tokentoken", false},
		{Channel{Kind: Gotify, Name: "x", Settings: Settings{URL: "http://g.example.com"}, Events: EventTypes}, "tokentoken", false},
		{Channel{Kind: Gotify, Name: "x", Settings: Settings{URL: "https://u:p@g.example.com"}, Events: EventTypes}, "tokentoken", false},
		{Channel{Kind: Gotify, Name: "x", Settings: Settings{URL: "https://g.example.com"}, Events: EventTypes}, "", false},
		{Channel{Kind: Gotify, Name: "x", Settings: Settings{URL: "https://g.example.com"}}, "tokentoken", false},
		{Channel{Kind: Gotify, Name: "x", Settings: Settings{URL: "https://g.example.com"}, Events: []EventType{"deploy.done"}}, "tokentoken", false},
		{Channel{Kind: Telegram, Name: "x", Settings: Settings{ChatID: "abc"}, Events: EventTypes}, bot, false},
		{Channel{Kind: Telegram, Name: "x", Settings: Settings{ChatID: "42"}, Events: EventTypes}, "not-a-token", false},
		{Channel{Kind: Email, Name: "x", Settings: Settings{Recipients: []string{"a@b.c\r\nBcc: x@y.z"}}, Events: EventTypes}, "", false},
		{Channel{Kind: Email, Name: "x", Events: EventTypes}, "", false},
		{Channel{Kind: Email, Name: "x", Settings: Settings{Recipients: []string{"a@example.com"}}, Events: EventTypes}, "secret", false},
		{Channel{Kind: Webhook, Name: "x", Settings: Settings{URL: "https://h.example.com"}, Events: EventTypes}, "short", false},
	}
	for i, b := range bad {
		if _, err := Validate(b.c, b.secret, b.has, false); err == nil {
			t.Errorf("bad case %d accepted", i)
		}
	}
	// Keeping the stored secret, and plain HTTP for tests.
	if _, err := Validate(Channel{Kind: Webhook, Name: "x", Settings: Settings{URL: "http://127.0.0.1:9/hook"}, Events: EventTypes}, "", true, true); err != nil {
		t.Fatal(err)
	}
	if !(Channel{Enabled: true, Events: []EventType{TaskFailed}}).Subscribed(TaskFailed) || (Channel{Events: []EventType{TaskFailed}}).Subscribed(TaskFailed) {
		t.Fatal("Subscribed")
	}
}
