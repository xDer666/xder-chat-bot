package main

// wake-probe: 用一段 wav 验证唤醒词检测是否命中（开发工具，不参与服务运行）。
import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"xder-chat-bot/server/internal/voice"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Println("usage: wake-probe <wav> <keyword> [keyword...]")
		return
	}
	root := os.Getenv("XDER_VOICE_ROOT")
	paths := voice.Paths{
		Root:       root,
		KWSEncoder: filepath.Join(root, "kws", "sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20", "encoder-epoch-13-avg-2-chunk-8-left-64.int8.onnx"),
		KWSDecoder: filepath.Join(root, "kws", "sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20", "decoder-epoch-13-avg-2-chunk-8-left-64.onnx"),
		KWSJoiner:  filepath.Join(root, "kws", "sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20", "joiner-epoch-13-avg-2-chunk-8-left-64.int8.onnx"),
		KWSTokens:  filepath.Join(root, "kws", "sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20", "tokens.txt"),
	}
	words := os.Args[2:]
	body, err := voice.Keywords(words)
	if err != nil {
		fmt.Println("keywords:", err)
		return
	}
	fmt.Println("关键词表:")
	fmt.Print(body)
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	decoded, err := voice.DecodePCM16WAV(raw, 16000)
	if err != nil {
		panic(err)
	}
	service := voice.NewWakeService(paths)
	hit, err := service.Detect(context.Background(), words, decoded.Samples, 16000)
	if err != nil {
		fmt.Println("detect:", err)
		return
	}
	if hit == "" {
		fmt.Println("结果: 未命中")
		return
	}
	fmt.Println("结果: 命中", hit)
}