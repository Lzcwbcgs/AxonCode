package app

import (
	"errors"
	"fmt"

	"axoncode/agent"
	"axoncode/config"
	"axoncode/runner"
	"axoncode/tools"
)

// SaveModels applies the same defaults and capability cache as startup.
// Archive changes (including renames) commit before model.yaml. If saving
// model.yaml fails, the archive stays committed and active models stay unchanged.
// Retrying with the same previous name is safe.
func (s *Service) SaveModels(cfg *config.Config, archive, previous string) (agent.ModelConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.busy() {
		return s.cfg.Models, runner.ErrBusy
	}
	// 存档失败时保留当前模型，并让设置界面显示错误而非保存成功。
	if archive != "" {
		if err := config.SaveProviderAs(archive, cfg, previous); err != nil {
			return s.cfg.Models, err
		}
	}
	if err := config.Save(cfg); err != nil {
		if archive != "" {
			return s.cfg.Models, fmt.Errorf("供应商已存档，但保存当前模型失败: %w", err)
		}
		return s.cfg.Models, err
	}
	loaded, err := config.Load()
	if err != nil {
		return s.cfg.Models, err
	}
	models := agent.ModelConfig{Flash: agent.ModelEntry(loaded.Flash), Pro: agent.ModelEntry(loaded.Pro)}
	caps := Settings().ModelCaps
	for _, entry := range []*agent.ModelEntry{&models.Flash, &models.Pro} {
		entry.Vision = caps[modelCapKey(*entry)].Vision
	}
	s.cfg.Models = models
	s.state.Pin, _ = models.Selected(s.state.Pin)
	tools.SetWriteContentLimit(agent.WriteContentLimitFor(models))
	s.probeVision()
	s.emit(Update{Kind: "models", Flash: models.Flash.Model, Pro: models.Pro.Model, State: State{Pin: s.state.Pin}})
	return models, nil
}

func (s *Service) SetReasoning(role, field, value string) (agent.ModelConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.cfg.Models, runner.ErrBusy
	}
	next := s.cfg.Models
	entry := &next.Flash
	if role == "pro" {
		entry = &next.Pro
	}
	switch field {
	case "thinking":
		entry.Thinking = value
	case "effort":
		entry.ReasoningEffort = value
	default:
		return next, errors.New("invalid reasoning field")
	}
	cfg, err := config.Load()
	if err != nil {
		return s.cfg.Models, err
	}
	cfg.Flash = config.ModelEntry(next.Flash)
	cfg.Pro = config.ModelEntry(next.Pro)
	if err := config.Save(cfg); err != nil {
		return s.cfg.Models, err
	}
	s.cfg.Models = next
	return next, nil
}

// ProviderChoices keeps preset entries separate from user-editable archives.
func ProviderChoices() ([]string, int) {
	choices := append([]string(nil), config.ProviderOptions...)
	split := len(choices)
	names, _ := config.ProviderNames()
	for _, name := range names {
		if !config.IsPresetProvider(name) {
			choices = append(choices, name)
		}
	}
	return choices, split
}
func ArchivedProvider(name string) (*config.Config, bool, error) {
	return config.LoadProvider(config.NormalizeProviderName(name))
}
func DeleteArchivedProvider(name string) error {
	if config.IsPresetProvider(name) {
		return errors.New("预设供应商不可删除")
	}
	return config.DeleteProvider(name)
}
func ProvidersFor(models agent.ModelConfig) ([]string, int, error) {
	names, err := config.ProviderNames()
	if err != nil {
		return nil, 0, err
	}
	entries, err := config.LoadProviders()
	if err != nil {
		return nil, 0, err
	}
	for i, name := range names {
		if c, ok := entries[name]; ok && c.Flash.Model == models.Flash.Model && c.Pro.Model == models.Pro.Model && c.Flash.BaseURL == models.Flash.BaseURL && c.Pro.BaseURL == models.Pro.BaseURL {
			return names, i, nil
		}
	}
	return names, 0, nil
}
