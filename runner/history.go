package runner

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"axoncode/agent"
	"axoncode/session"
)

const historyFile = "history.gob"

type turnStore struct {
	latestUsage     *agent.UsageInfo
	lastUsageSave   time.Time
	session         *session.Manager
	history         []agent.ChatMessage
	userText        string
	prefixSignature string
	reply           strings.Builder
	err             error
	summaryErr      error
	version         *session.HistoryVersion
}

func newTurnStore(req Request) *turnStore {
	s := &turnStore{version: req.historyVersion, history: slices.Clone(req.History), userText: req.UserText, prefixSignature: req.PrefixSignature}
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
		s.saveHistory(msg.Appended)
	case agent.CompactedMsg:
		if len(msg.History) > 0 {
			s.history = ConversationMessages(msg.History)
		}
		// A truncated history is only usable together with its summary.
		s.summaryErr = s.session.SaveSummary(msg.Summary)
		if s.summaryErr == nil {
			s.saveHistory(0)
			s.session.ClearShadow()
		}
	case agent.PrefixSnapshotMsg:
		s.session.SavePrefixSnapshot(s.prefixSignature, msg.Model, msg.SystemPrompt, msg.ToolSpecsJSON)
	case agent.UsageMsg:
		s.latestUsage = &msg.Usage
		if time.Since(s.lastUsageSave) >= 5*time.Second {
			s.flushUsage()
		}
	}
}

func (s *turnStore) flushUsage() {
	if u := s.latestUsage; u != nil {
		s.session.SaveUsage(u.PromptTokens, u.CompletionTokens, u.PromptCacheHitTokens, u.PromptCacheMissTokens)
		s.latestUsage = nil
		s.lastUsageSave = time.Now()
	}
}

func (s *turnStore) saveHistory(appended int) {
	if s.summaryErr == nil {
		s.version, s.err = saveHistoryUpdate(s.session, s.history, s.version, appended)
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
	_, err := saveHistoryUpdate(m, h, nil, 0)
	return err
}

func (req *Request) SaveSubmittedHistory() error {
	var err error
	req.historyVersion, err = saveHistoryUpdate(req.Session, req.History, nil, 0)
	return err
}

func saveHistoryUpdate(m *session.Manager, h []agent.ChatMessage, base *session.HistoryVersion, appended int) (*session.HistoryVersion, error) {
	return session.SaveHistoryUpdate(m, h, func(msg agent.ChatMessage) agent.ChatMessage {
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
	}, equalHistory, base, appended)
}

// Used at turn boundaries and for untrusted replacements, never per tool append.
func equalHistory(a, b []agent.ChatMessage) bool {
	return slices.EqualFunc(a, b, func(x, y agent.ChatMessage) bool {
		return x.Role == y.Role && x.Content == y.Content && x.ReasoningContent == y.ReasoningContent &&
			x.ToolCallID == y.ToolCallID && x.Name == y.Name && x.OCRImageHash == y.OCRImageHash && x.WorkingMode == y.WorkingMode &&
			slices.Equal(x.ToolCalls, y.ToolCalls) && slices.Equal(x.ImagePaths, y.ImagePaths) &&
			slices.EqualFunc(x.ContentParts, y.ContentParts, func(p, q agent.ContentPart) bool {
				return p.Type == q.Type && p.Text == q.Text && (p.ImageURL == q.ImageURL || (p.ImageURL != nil && q.ImageURL != nil && *p.ImageURL == *q.ImageURL))
			})
	})
}
