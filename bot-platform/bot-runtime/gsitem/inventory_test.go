package gsitem

import (
	"bytes"
	"reflect"
	"testing"

	"kiemthe/bot-platform/bot-runtime/gsprotocol"
)

func TestParseUIScriptPipeSeparatedSelectDialog(t *testing.T) {
	content := []byte("Chon dong doi|Administrator|GameMaster|bo qua\x00")
	payload := make([]byte, 13+len(content))
	payload[0] = ProtocolUIScript
	payload[3] = UISelectDialog
	payload[4] = 2
	payload[5] = 0
	payload[6] = 7
	gsprotocol.PutI32(payload, 7, 1234)
	gsprotocol.PutU16(payload, 11, uint16(len(content)))
	copy(payload[13:], content)

	script, ok := ParseUIScript(payload)
	if !ok {
		t.Fatal("ParseUIScript rejected a valid select dialog")
	}
	if script.UIID != UISelectDialog || script.OptionNum != 2 || script.Param1 != 0 || script.Param2 != 7 || script.Param != 1234 {
		t.Fatalf("unexpected dialog metadata: %+v", script)
	}
	if script.Question != "Chon dong doi" {
		t.Fatalf("Question = %q, want %q", script.Question, "Chon dong doi")
	}
	wantOptions := []string{"Administrator", "GameMaster"}
	if !reflect.DeepEqual(script.Options, wantOptions) {
		t.Fatalf("Options = %#v, want %#v", script.Options, wantOptions)
	}
	if !bytes.Equal(script.Raw, content) {
		t.Fatalf("Raw = %q, want %q", script.Raw, content)
	}
}

func TestBuildSelectUI(t *testing.T) {
	packet := BuildSelectUI(2, 3, 0x01020304, -2)
	want := []byte{
		ProtocolSelectUI,
		2, 0, 0, 0,
		3, 0, 0, 0,
		4, 3, 2, 1,
		0xfe, 0xff, 0xff, 0xff,
	}
	if !bytes.Equal(packet, want) {
		t.Fatalf("BuildSelectUI() = %v, want %v", packet, want)
	}
}
