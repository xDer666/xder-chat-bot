package voice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"xder-chat-bot/server/internal/domain"
)

func TestBreezeServiceMissingFiles(t *testing.T) {
	root := t.TempDir()
	serverPath := filepath.Join(root, "breeze-server")
	modelPath := filepath.Join(root, "model.gguf")
	service := NewBreezeService(BreezeOptions{
		ServerExe: serverPath,
		Model:     modelPath,
		VoicesDir: filepath.Join(root, "voices"),
		LogFile:   filepath.Join(root, "breeze.log"),
	})
	status := service.Status()
	if status.State != domain.VoiceStateMissing {
		t.Fatalf("initial state = %q, want missing", status.State)
	}
	if !strings.Contains(status.Message, "缺少 Breeze-TTS 文件：") || !strings.Contains(status.Message, "请运行 npm run voice:setup。") {
		t.Fatalf("unexpected missing message: %q", status.Message)
	}
	if !strings.Contains(status.Message, serverPath) || !strings.Contains(status.Message, modelPath) {
		t.Fatalf("missing message should list both files: %q", status.Message)
	}
	if baseURL := service.BaseURL(); baseURL != "" {
		t.Fatalf("BaseURL before start = %q, want empty", baseURL)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := service.Prepare(ctx); err == nil || err.Error() != status.Message {
		t.Fatalf("Prepare error = %v, want %q", err, status.Message)
	}
	service.Shutdown()
	service.Shutdown()
	if baseURL := service.BaseURL(); baseURL != "" {
		t.Fatalf("BaseURL after Shutdown = %q, want empty", baseURL)
	}
	if after := service.Status(); after.State != domain.VoiceStateMissing {
		t.Fatalf("missing state changed after Shutdown: %+v", after)
	}
}
