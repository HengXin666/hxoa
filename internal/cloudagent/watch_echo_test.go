package cloudagent

import (
	"testing"

	"github.com/HengXin666/hxoa/internal/proto"
)

// BotArk echoes a send as a user message under the reply's id; upstream keeps
// the reply there and the send under its own id. That is not a missed event.
func TestEchoOfSendIsNotDesync(t *testing.T) {
	up := []entry{
		{msg: msgOf("u1", "user", "hello prompt")},
		{msg: msgOf("r1", "assistant", "")},
	}
	c := entry{msg: msgOf("r1", "user", "hello prompt")}
	if !echoOfSend(c, up[1], up, map[string]bool{}) {
		t.Fatal("echo under the reply id must be harmless")
	}
	other := entry{msg: msgOf("r1", "user", "something else")}
	if echoOfSend(other, up[1], up, map[string]bool{}) {
		t.Fatal("a real role change must still be reported")
	}
}

func msgOf(id, role, text string) proto.CloudMessage {
	return proto.CloudMessage{ID: id, Role: role, Text: text}
}
