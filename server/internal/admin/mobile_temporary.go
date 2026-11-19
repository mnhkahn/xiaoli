package admin

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudwego/eino/schema"
)

func (m *mobileAPI) readImage(s *mobileSession, img mobileImage) ([]byte, error) {
	if !s.Temporary {
		return os.ReadFile(filepath.Join(m.dir, "media-"+img.ID))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data := s.Media[img.ID]
	if data == nil {
		return nil, fmt.Errorf("图片不存在")
	}
	return data, nil
}
func (m *mobileAPI) readDocument(s *mobileSession, file mobileFile, text bool) ([]byte, error) {
	suffix := ""
	if text {
		suffix = ".txt"
	}
	if !s.Temporary {
		return os.ReadFile(filepath.Join(m.dir, "file-"+file.ID+suffix))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data := s.Media["file-"+file.ID+suffix]
	if data == nil {
		return nil, fmt.Errorf("文档不存在")
	}
	return data, nil
}
func (m *mobileAPI) discardTemporary(w http.ResponseWriter, r *http.Request, s *mobileSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !s.Temporary {
		mobileError(w, 400, "仅能关闭临时会话")
		return
	}
	if s.Cancel != nil {
		s.Cancel()
	}
	delete(m.sessions, s.ID)
	s.Media = nil
	writeJSON(w, 200, map[string]bool{"discarded": true})
}
func (m *mobileAPI) pruneTemporary(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		if s.Temporary && !s.Busy && now.Sub(s.Updated) > time.Hour {
			delete(m.sessions, id)
			s.Media = nil
		}
	}
}
func (m *mobileAPI) runTemporary(ctx context.Context, s *mobileSession, text string, images []schema.MessageInputPart, stream, thinking func(string) bool) (string, error) {
	m.mu.Lock()
	history := append([]mobileMessage{}, s.Messages...)
	model := s.Model
	m.mu.Unlock()
	msgs := []*schema.Message{}
	for _, message := range history {
		if message.Role == "assistant" && message.Status != "complete" {
			continue
		}
		if message.Role == "user" { // The final user turn is added separately with its parsed attachments.
			if message.ID == history[len(history)-2].ID {
				continue
			}
			parts := []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: message.Text}}
			for _, img := range message.Images {
				data, err := m.readImage(s, img)
				if err != nil {
					return "", err
				}
				encoded := base64.StdEncoding.EncodeToString(data)
				parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &encoded, MIMEType: img.MIME}}})
			}
			for _, f := range message.Files {
				data, err := m.readDocument(s, f, true)
				if err != nil {
					return "", err
				}
				parts[0].Text += "\n附件数据：\n" + string(data)
			}
			msgs = append(msgs, &schema.Message{Role: schema.User, UserInputMultiContent: parts})
		} else if message.Text != "" {
			msgs = append(msgs, schema.AssistantMessage(message.Text, nil))
		}
	}
	parts := append([]schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: text}}, images...)
	msgs = append(msgs, &schema.Message{Role: schema.User, UserInputMultiContent: parts})
	return m.server.agent.ChatMobileTemporary(ctx, model, msgs, stream, thinking)
}

func (m *mobileAPI) storeTemporary(s *mobileSession, key string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.ID] != s || s.Media == nil {
		return fmt.Errorf("临时对话已关闭")
	}
	total, own := 0, 0
	for _, session := range m.sessions {
		if session.Temporary {
			for _, blob := range session.Media {
				total += len(blob)
				if session == s {
					own += len(blob)
				}
			}
		}
	}
	if own+len(data) > 32<<20 || total+len(data) > 64<<20 {
		return fmt.Errorf("临时附件空间不足，请关闭旧对话或减少附件")
	}
	s.Media[key] = data
	return nil
}
func (m *mobileAPI) removeSessionImages(s *mobileSession, images []mobileImage) {
	if s.Temporary {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, img := range images {
			delete(s.Media, img.ID)
		}
		return
	}
	for _, img := range images {
		os.Remove(filepath.Join(m.dir, "media-"+img.ID))
	}
}
func (m *mobileAPI) removeSessionFiles(s *mobileSession, files []mobileFile) {
	if s.Temporary {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, f := range files {
			delete(s.Media, "file-"+f.ID)
			delete(s.Media, "file-"+f.ID+".txt")
		}
		return
	}
	m.removeFiles(files)
}
