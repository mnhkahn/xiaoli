package runtime

import (
	"context"
	"fmt"
	"github.com/cloudwego/eino/schema"
	agentbuiltin "github.com/mnhkahn/xiaoli/internal/agent/tool/builtin"
)

// SeedMobileConversation initializes a new mobile branch with visible dialogue
// only. Authorization/checkpoint state and tool messages are never copied.
func (a *Agent) SeedMobileConversation(ctx context.Context, id, device string, msgs []*schema.Message) error {
	if a.sessionMgr == nil {
		return fmt.Errorf("sessions unavailable")
	}
	info, err := a.sessionMgr.Get(ctx, id)
	if err != nil || info.ChannelName != "android" || info.ChannelUser != device {
		return fmt.Errorf("invalid mobile session owner")
	}
	clean := make([]*schema.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role != schema.User && m.Role != schema.Assistant {
			return fmt.Errorf("invalid branch role")
		}
		clean = append(clean, &schema.Message{Role: m.Role, Content: m.Content, UserInputMultiContent: append([]schema.MessageInputPart{}, m.UserInputMultiContent...)})
	}
	if err = a.memory.Save(ctx, id, trimMobileHistory(clean, 8<<20)); err != nil {
		return err
	}
	a.sessionMgr.UpdateAfterChat(ctx, id, len(clean))
	return nil
}

// MobileMemory exposes only this paired device's Android memory namespace.
func (a *Agent) MobileMemory(device string) agentbuiltin.MemoryBackend {
	if a.memory == nil {
		return nil
	}
	backends := a.memory.MemoryBackends("android", device)
	if backends == nil {
		return nil
	}
	return backends.Channel
}

type disablePersonalMemoryKey struct{}

func personalMemoryDisabled(ctx context.Context) bool {
	disabled, _ := ctx.Value(disablePersonalMemoryKey{}).(bool)
	return disabled
}

// Bound retained inline image data independently of the number of text turns.
// Original media remains in the private mobile attachment store for resubmission.
func trimMobileHistory(messages []*schema.Message, budget int) []*schema.Message {
	clean := make([]*schema.Message, len(messages))
	remaining := budget
	for i := len(messages) - 1; i >= 0; i-- {
		copyMessage := *messages[i]
		if len(copyMessage.UserInputMultiContent) > 0 {
			parts := []schema.MessageInputPart{}
			omitted := false
			for _, part := range copyMessage.UserInputMultiContent {
				if part.Type == schema.ChatMessagePartTypeImageURL && part.Image != nil && part.Image.Base64Data != nil {
					size := len(*part.Image.Base64Data)
					if size > remaining {
						omitted = true
						continue
					}
					remaining -= size
				}
				parts = append(parts, part)
			}
			if omitted {
				parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: "部分较早图片未随当前上下文提供。若问题依赖这些图片，请用户重新附上；不要猜测图片内容。"})
			}
			copyMessage.UserInputMultiContent = parts
		}
		clean[i] = &copyMessage
	}
	return clean
}
