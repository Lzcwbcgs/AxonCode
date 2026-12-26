package app

import (
	"context"
	"strings"
	"sync"
	"time"

	"axoncode/skill"
)

type RemoteSkill = skill.RemoteSkillInfo
type SkillInfo = skill.Metadata

// Serialize filesystem changes across adapters, without locking the running turn
// during network requests. A new catalogue takes effect at the next turn.
type Skills struct {
	mu     sync.Mutex
	loader *skill.Loader
	owner  *Service
}

func (s *Skills) Available() ([]SkillInfo, []string) {
	return s.loader.List(), s.loader.AllDirs()
}

func (s *Skills) Installed() ([]SkillInfo, error) { return skill.InstalledList() }
func (s *Skills) Builtin(name string) bool        { return skill.IsBuiltin(name) }
func (s *Skills) Search(ctx context.Context, q string) ([]RemoteSkill, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return skill.SearchSkills(ctx, strings.TrimSpace(q), "")
}

func (s *Skills) Install(src string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name, err := skill.Install(strings.TrimSpace(src))
	if err == nil {
		s.refresh()
	}
	return name, err
}

func (s *Skills) InstallSource(ctx context.Context, source, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == "" {
		source = skill.SourceIDClawhub
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	name, err := skill.InstallFromSource(ctx, source, ref)
	if err == nil {
		s.refresh()
	}
	return name, err
}

func (s *Skills) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := skill.Delete(name); err != nil {
		return err
	}
	s.refresh()
	return nil
}

func (s *Skills) refresh() {
	if s.owner == nil || s.loader == nil {
		return
	}
	catalog := skill.Catalog(s.loader)
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	s.owner.cfg.SkillCatalog = catalog
	s.owner.emit(Update{Kind: "skills", Text: catalog})
}

func DirectSkillSource(src string) bool {
	for _, prefix := range []string{"https://", "http://", "/", "./", "../", "~"} {
		if strings.HasPrefix(src, prefix) {
			return true
		}
	}
	return len(src) > 2 && src[1] == ':' && (src[2] == '/' || src[2] == '\\')
}
