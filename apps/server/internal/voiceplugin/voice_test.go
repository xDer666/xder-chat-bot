package voiceplugin

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

// makePCM16WAV builds a minimal 16-bit mono PCM WAV payload. This test moved
// here with decodeReferenceAudio, so the helper it needs moved with it.
func makePCM16WAV(sampleRate, sampleCount int) []byte {
	dataSize := sampleCount * 2
	buffer := make([]byte, 44+dataSize)
	copy(buffer[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buffer[4:8], uint32(36+dataSize))
	copy(buffer[8:12], "WAVE")
	copy(buffer[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buffer[16:20], 16)
	binary.LittleEndian.PutUint16(buffer[20:22], 1)
	binary.LittleEndian.PutUint16(buffer[22:24], 1)
	binary.LittleEndian.PutUint32(buffer[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buffer[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buffer[32:34], 2)
	binary.LittleEndian.PutUint16(buffer[34:36], 16)
	copy(buffer[36:40], "data")
	binary.LittleEndian.PutUint32(buffer[40:44], uint32(dataSize))
	return buffer
}

// TestDecodeReferenceAudioAcceptsDataURLAndRejectsInvalidWAV belongs with
// decodeReferenceAudio: the voice clone route and its helpers live in this
// plugin package, so the unit test follows the code under test.
func TestDecodeReferenceAudioAcceptsDataURLAndRejectsInvalidWAV(t *testing.T) {
	wav := makePCM16WAV(16000, 10)
	encoded := base64.StdEncoding.EncodeToString(wav)
	urlSafe := strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(encoded)
	withInvalid := encoded[:len(encoded)/2] + "!!!\n*" + encoded[len(encoded)/2:] + "=ignored"
	for _, value := range []string{
		encoded,
		urlSafe,
		withInvalid,
		"data:audio/wav;base64," + encoded,
		"data:application/octet-stream;base64," + urlSafe + "\n",
	} {
		decoded, err := decodeReferenceAudio(value)
		if err != nil {
			t.Fatalf("decodeReferenceAudio(%q...): %v", value[:min(20, len(value))], err)
		}
		if !bytes.Equal(decoded, wav) {
			t.Fatalf("decoded reference audio differs")
		}
	}
	for _, value := range []string{
		"",
		"not-base64!",
		base64.StdEncoding.EncodeToString([]byte("RIFFxxxxWAVEshort")),
		base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0}, 64)),
	} {
		if _, err := decodeReferenceAudio(value); err == nil {
			t.Fatalf("decodeReferenceAudio(%q) should fail", value)
		}
	}
}
