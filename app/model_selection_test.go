package app

import (
	"axoncode/agent"
	"testing"
)

func TestManualSelectionPersists(t *testing.T) {
	s := testService(t, "")
	old := Settings().ModelPin
	t.Cleanup(func() { UpdateSettings(func(p *Preferences) { p.ModelPin = old }) })
	if s.SetControl("routing", "pro") == nil {
		t.Fatal("accepted an unconfigured slot")
	}
	s.cfg.Models.Pro = agent.ModelEntry{Model: "second", ContextWindow: 10000}
	s.cfg.Models.Flash.ContextWindow = 20000
	if s.SetControl("routing", "auto") == nil {
		t.Fatal("accepted removed auto setting")
	}
	if err := s.SetControl("routing", "pro"); err != nil {
		t.Fatal(err)
	}
	first := s.cfg.Session.CurrentConversation()
	if err := s.NewSession(); err != nil {
		t.Fatal(err)
	}
	if s.cfg.Session.LoadModelPin() != "pro" || s.Snapshot().Pin != "pro" || s.window() != 10000 {
		t.Fatal("new session did not inherit Pro")
	}
	if err := s.SetControl("routing", "flash"); err != nil {
		t.Fatal(err)
	}
	if s.window() != 20000 {
		t.Fatal("wrong compression window for Flash")
	}
	if err := s.Switch(first); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Pin != "pro" || ModelPinDefault() != "flash" {
		t.Fatal("session preference overrode global default")
	}
	s.cfg.Session.SaveModelPin("auto")
	if err := s.Switch(first); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().Pin != "flash" {
		t.Fatal("legacy auto did not resolve to Flash")
	}
}
