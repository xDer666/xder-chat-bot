package voice

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebSocketTextBinaryRoundTrip(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		ws, err := AcceptWebSocket(writer, request)
		if err != nil {
			t.Errorf("AcceptWebSocket: %v", err)
			return
		}
		defer ws.Close()
		for index := 0; index < 2; index++ {
			opcode, payload, err := ws.ReadMessage()
			if err != nil {
				t.Errorf("server ReadMessage: %v", err)
				return
			}
			if opcode != 1 {
				t.Errorf("server opcode = %d, want text", opcode)
				return
			}
			if err := ws.WriteText(payload); err != nil {
				t.Errorf("WriteText: %v", err)
				return
			}
			if err := ws.WriteBinary([]byte{0x01, 0x00, 0xff, 0x7f}); err != nil {
				t.Errorf("WriteBinary: %v", err)
				return
			}
		}
	}))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := DialWebSocket(ctx, endpoint)
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer client.Close()
	for _, text := range []string{"你好", "第二段"} {
		if err := client.WriteText([]byte(text)); err != nil {
			t.Fatalf("client WriteText: %v", err)
		}
		opcode, payload, err := client.ReadMessage()
		if err != nil || opcode != 1 || string(payload) != text {
			t.Fatalf("echo = %d %q %v, want text %q", opcode, payload, err, text)
		}
		opcode, payload, err = client.ReadMessage()
		if err != nil || opcode != 2 || !bytes.Equal(payload, []byte{0x01, 0x00, 0xff, 0x7f}) {
			t.Fatalf("binary = %d %x %v", opcode, payload, err)
		}
	}
}

func TestWebSocketRejectsNonUpgrade(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	if _, err := AcceptWebSocket(httptest.NewRecorder(), request); err == nil {
		t.Fatal("plain HTTP request should not upgrade")
	}
}
