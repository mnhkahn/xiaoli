package runtime

import (
	"github.com/cloudwego/eino/schema"
	"testing"
)

func TestMobileImageHistoryIsBoundedWithoutChangingOriginalMessages(t *testing.T) {
	data := "base64-original"
	image := schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{Base64Data: &data, MIMEType: "image/png"}}}
	first := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "较早问题"}, image}}
	last := &schema.Message{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: "最新问题"}, image}}
	trimmed := trimMobileHistory([]*schema.Message{first, last}, len(data))
	if len(first.UserInputMultiContent) != 2 || len(last.UserInputMultiContent) != 2 {
		t.Fatal("mutated original messages")
	}
	if trimmed[0].UserInputMultiContent[1].Type != schema.ChatMessagePartTypeText || trimmed[1].UserInputMultiContent[1].Type != schema.ChatMessagePartTypeImageURL {
		t.Fatal("did not preserve newest image or disclose omission")
	}
}
