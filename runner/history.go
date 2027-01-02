package runner

import (
	"fmt"
	"slices"
	"strings"

	"axoncode/agent"
	"axoncode/session"
)

const historyFile = "history.gob"

type turnStore struct {
	session         *session.Manager
	history         []agent.ChatMessage
	userText        string
	prefixSignature string
	reply           strings.Builder
	err             error
	summaryErr      error
}

func newTurnStore(req Request) *turnStore {
	s := &turnStore{history: slices.Clone(req.History), userText: req.UserText, prefixSignature: req.PrefixSignature}
	if req.Session != nil {
		s.session = req.Session.PinConversation()
	}
	return s
}

func (s *turnStore) apply(event agent.Event) {
	if s.session == nil {
		return
	}
	switch msg := event.(type) {
	case agent.TokenMsg:
		s.reply.WriteString(string(msg))
	case agent.ToolCallResultMsg:
		s.reply.Reset()
	case agent.HistoryUpdateMsg:
		s.history = ConversationMessages(msg.History)
		s.saveHistory()
	case agent.CompactedMsg:
		if len(msg.History) > 0 {
			s.history = ConversationMessages(msg.History)
		}
		// A truncated history is only usable together with its summary.
		s.summaryErr = s.session.SaveSummary(msg.Summary)
		if s.summaryErr == nil {
			s.saveHistory()
			s.session.ClearShadow()
		}
	case agent.PrefixSnapshotMsg:
		s.session.SavePrefixSnapshot(s.prefixSignature, msg.Model, msg.SystemPrompt, msg.ToolSpecsJSON)
	case agent.UsageMsg:
		u := msg.Usage
		s.session.SaveUsage(u.PromptTokens, u.CompletionTokens, u.PromptCacheHitTokens, u.PromptCacheMissTokens)
	}
}

func (s *turnStore) saveHistory() {
	if s.summaryErr == nil {
		s.err = SaveHistory(s.session, s.history)
	}
}

func (s *turnStore) finish() error {
	if s.session == nil {
		return nil
	}
	if s.summaryErr != nil {
		return fmt.Errorf("save summary: %w", s.summaryErr)
	}
	if s.err != nil {
		return fmt.Errorf("save conversation: %w", s.err)
	}
	if err := s.session.Append("user", s.userText); err != nil {
		return fmt.Errorf("save conversation: %w", err)
	}
	if err := s.session.Append("assistant", s.reply.String()); err != nil {
		return fmt.Errorf("save conversation: %w", err)
	}
	return nil
}

// ConversationMessages removes the request-specific system prompt before storing history.
func ConversationMessages(history []agent.ChatMessage) []agent.ChatMessage {
	if len(history) > 0 && history[0].Role == "system" {
		return history[1:]
	}
	return history
}

// LoadHistory restores the structured history, falling back to the conversation's JSONL.
// The second return value reports whether the text-only fallback was used.
func LoadHistory(sess *session.Manager) ([]agent.ChatMessage, bool) {
	var history []agent.ChatMessage
	if err := sess.LoadGob(historyFile, &history); err == nil {
		return history, false
	}
	turns := 20
	if sess.LoadSummary() != "" {
		turns = 10
	}
	for _, entry := range sess.LoadConversationTurns(turns) {
		history = append(history, agent.ChatMessage{Role: entry.Role, Content: entry.Content})
	}
	return history, true
}

// SaveHistory keeps an independent prefix so edits to nested slices force a checkpoint.
func SaveHistory(m *session.Manager, h []agent.ChatMessage) error {
	return session.SaveHistory(m, h, func(msg agent.ChatMessage) agent.ChatMessage {
		msg.ImagePaths = slices.Clone(msg.ImagePaths)
		msg.ToolCalls = slices.Clone(msg.ToolCalls)
		msg.ContentParts = slices.Clone(msg.ContentParts)
		for i, p := range msg.ContentParts {
			if p.ImageURL != nil {
				img := *p.ImageURL
				msg.ContentParts[i].ImageURL = &img
			}
		}
		return msg
	})
}
