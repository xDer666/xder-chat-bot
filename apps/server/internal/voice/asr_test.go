package voice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"xder-chat-bot/server/internal/domain"
)

func TestAsrServiceMissingFilesAndThreads(t *testing.T) {
	root := t.TempDir()
	modelPath := filepath.Join(root, "model.int8.onnx")
	tokensPath := filepath.Join(root, "tokens.txt")
	service := NewAsrService(modelPath, tokensPath, 0)
	if service.threads < 2 || service.threads > 6 {
		t.Fatalf("automatic thread count = %d, want 2..6", service.threads)
	}
	if explicit := NewAsrService(modelPath, tokensPath, 3); explicit.threads != 3 {
		t.Fatalf("explicit thread count = %d, want 3", explicit.threads)
	}
	status := service.Status()
	if status.State != domain.VoiceStateMissing {
		t.Fatalf("initial state = %q, want missing", status.State)
	}
	if !strings.Contains(status.Message, "缺少 SenseVoice 模型文件：") || !strings.Contains(status.Message, "请运行 npm run voice:setup。") {
		t.Fatalf("unexpected missing message: %q", status.Message)
	}
	if !strings.Contains(status.Message, modelPath) || !strings.Contains(status.Message, tokensPath) {
		t.Fatalf("missing message should list both files: %q", status.Message)
	}
	if err := service.Load(context.Background()); err == nil || err.Error() != status.Message {
		t.Fatalf("Load error = %v, want %q", err, status.Message)
	}
	if _, err := service.Transcribe(context.Background(), []float32{0.1}, 16000); err == nil || err.Error() != status.Message {
		t.Fatalf("Transcribe on missing model error = %v, want %q", err, status.Message)
	}
}
